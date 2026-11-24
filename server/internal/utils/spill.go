package utils

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// SpillWriter 在内存队列打满时把记录以 JSONL 追加到磁盘，
// 用于"既不阻塞请求、也不丢数据"的降级路径（方案 F-05 / F-26）。
//
// 设计取舍：写入走 bufio，不做 fsync，追求最低延迟；进程崩溃可能丢失最后若干行，
// 正常退出由 Close 刷盘。单个文件超过 maxSpillBytes 时轮转为 .1，启动时按 .1 → 主文件
// 的顺序回灌，避免长期积压撑满磁盘。
type SpillWriter struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	buf     *bufio.Writer
	written int64
	count   atomic.Int64
}

// maxSpillBytes 单文件轮转阈值（64MB）。
const maxSpillBytes = 64 << 20

// NewSpillWriter 创建应急落盘写入器；path 为空时 Append 直接返回错误。
func NewSpillWriter(path string) *SpillWriter {
	return &SpillWriter{path: path}
}

// Count 返回本次进程运行期间写入应急文件的条数。
func (s *SpillWriter) Count() int64 {
	if s == nil {
		return 0
	}
	return s.count.Load()
}

// Append 将一条记录序列化为 JSON 后追加写入。
func (s *SpillWriter) Append(v any) error {
	if s == nil || s.path == "" {
		return os.ErrInvalid
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		if err := s.openLocked(); err != nil {
			return err
		}
	}
	// 超过阈值时轮转，避免长期降级撑满磁盘；若 .1 已存在（尚未回灌）则不轮转，优先保数据。
	if s.written > 0 && s.written+int64(len(data)+1) > maxSpillBytes {
		if _, err := os.Stat(s.path + ".1"); os.IsNotExist(err) {
			if rerr := s.rotateLocked(); rerr != nil {
				return rerr
			}
		}
	}
	if _, err := s.buf.Write(data); err != nil {
		return err
	}
	if err := s.buf.WriteByte('\n'); err != nil {
		return err
	}
	// 缓冲达到阈值时刷盘，避免长时间驻留内存；不做 fsync。
	if s.buf.Buffered() >= 32<<10 {
		if err := s.buf.Flush(); err != nil {
			return err
		}
	}
	s.written += int64(len(data) + 1)
	s.count.Add(1)
	return nil
}

// openLocked 打开（或创建）应急文件并初始化缓冲；调用方需持有 s.mu。
func (s *SpillWriter) openLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	s.file = f
	s.buf = bufio.NewWriterSize(f, 64<<10)
	s.written = st.Size()
	return nil
}

// rotateLocked 关闭当前文件并改名为 .1，随后重新打开主文件；调用方需持有 s.mu。
func (s *SpillWriter) rotateLocked() error {
	if s.buf != nil {
		if err := s.buf.Flush(); err != nil {
			return err
		}
		s.buf = nil
	}
	if s.file != nil {
		if err := s.file.Close(); err != nil {
			return err
		}
		s.file = nil
	}
	if err := os.Rename(s.path, s.path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.written = 0
	return s.openLocked()
}

// Drain 按 .1 → 主文件的顺序回灌全部行；仅当某个文件的所有行都处理成功时才删除该文件。
// 任一行处理失败会保留该文件及后续文件，便于下次启动重试（可能产生少量重复，统计型数据可接受）。
func (s *SpillWriter) Drain(fn func(line []byte) error) error {
	if s == nil || s.path == "" {
		return nil
	}

	s.mu.Lock()
	if s.buf != nil {
		_ = s.buf.Flush()
	}
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
		s.buf = nil
	}
	s.mu.Unlock()

	for _, path := range []string{s.path + ".1", s.path} {
		if err := s.drainFile(path, fn); err != nil {
			return err
		}
	}
	s.written = 0
	s.count.Store(0)
	return nil
}

// drainFile 回灌单个文件；全部行处理成功后才删除。
func (s *SpillWriter) drainFile(path string, fn func(line []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var lines [][]byte
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		lines = append(lines, append([]byte(nil), line...))
	}
	scanErr := sc.Err()
	_ = f.Close()
	if scanErr != nil {
		return scanErr
	}

	for _, line := range lines {
		if err := fn(line); err != nil {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Close 刷盘并关闭文件句柄。
func (s *SpillWriter) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf != nil {
		if err := s.buf.Flush(); err != nil {
			return err
		}
		s.buf = nil
	}
	if s.file != nil {
		err := s.file.Close()
		s.file = nil
		return err
	}
	return nil
}
