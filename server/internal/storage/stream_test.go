package storage

import (
	"bytes"
	"io"
	"testing"
)

// TestPipeWriteCloserSuccess 验证流式写入：Close 前写完声明大小，Close 返回 nil 且数据完整。
func TestPipeWriteCloserSuccess(t *testing.T) {
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	var got bytes.Buffer
	go func() {
		_, err := io.Copy(&got, pr)
		errCh <- err
	}()

	w := newPipeWriteCloser(pw, 5, errCh)
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close 期望成功，实际 %v", err)
	}
	if got.String() != "hello" {
		t.Errorf("后端收到数据期望 hello，实际 %q", got.String())
	}
}

// TestPipeWriteCloserShortWrite 验证实际写入少于声明大小时按失败处理，避免产出被截断的对象。
func TestPipeWriteCloserShortWrite(t *testing.T) {
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, pr)
		errCh <- err
	}()

	w := newPipeWriteCloser(pw, 10, errCh)
	if _, err := w.Write([]byte("hi")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := w.Close(); err == nil {
		t.Fatal("写入字节数不足时应返回错误")
	}

	// 重复 Close 应保持幂等，不阻塞。
	if err := w.Close(); err == nil {
		t.Fatal("重复 Close 应返回同一错误")
	}
}
