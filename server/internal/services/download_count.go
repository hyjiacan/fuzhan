package services

import (
	"sync"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"

	"gorm.io/gorm"
)

const (
	// DownloadCountFlushInterval 下载计数攒批落库的时间上限（距最近一次入队最多等待该时长）
	DownloadCountFlushInterval = 2 * time.Second
	// DownloadCountMaxPending 内存待落库计数映射达到该条目数即提前刷盘，控制峰值内存
	DownloadCountMaxPending = 256
	// DownloadCountBuffer 增量请求排队缓冲上限。缓冲满时丢弃计数（背压保护），不阻塞下载热路径
	DownloadCountBuffer = 1024
	// downloadCountBatchSize 单条 CASE 批量 UPDATE 覆盖的最大路径数
	downloadCountBatchSize = 500
	// downloadCountDrainTimeout 退出时等待排空的上限：排空是尽力而为，DB 卡顿时不能让关闭流程无限期挂住
	downloadCountDrainTimeout = 10 * time.Second
)

// downloadCountRecorder 下载计数批量记录器。
// 下载热路径只需把 fullPath 追加进有界缓冲（非阻塞 send），后台 worker 周期攒批，
// 按路径聚合后用单条 UPDATE（download_count = download_count + n）批量落库，
// 消除"每次下载同步 UPDATE 一次索引表"的写放大与请求线程阻塞。
// 计数最终一致（最迟 DownloadCountFlushInterval 内落库），对下载计数器可接受。
type downloadCountRecorder struct {
	db   *gorm.DB
	ch   chan downloadCountIncrement
	done chan struct{}
	wg   sync.WaitGroup

	mu      sync.Mutex
	pending map[string]*downloadCountPending
}

// downloadCountIncrement 一次待落库的计数增量（路径 + 产生该次下载的渠道）
type downloadCountIncrement struct {
	path    string
	channel string
}

// downloadCountPending 单路径的累计计数：total 为全渠道次数，web 为其中 web 渠道次数。
type downloadCountPending struct {
	total int
	web   int
}

var (
	countRec     *downloadCountRecorder
	countRecLock sync.Mutex // 保护 countRec 的初始化/停用
)

// InitDownloadCountRecorder 初始化全局下载计数批量记录器（幂等）。
func InitDownloadCountRecorder(db *gorm.DB) {
	if db == nil {
		return
	}
	countRecLock.Lock()
	defer countRecLock.Unlock()
	if countRec != nil {
		return
	}
	r := &downloadCountRecorder{
		db:      db,
		ch:      make(chan downloadCountIncrement, DownloadCountBuffer),
		done:    make(chan struct{}),
		pending: make(map[string]*downloadCountPending),
	}
	r.wg.Add(1)
	go r.worker()
	countRec = r
}

// SubmitDownloadCountIncrement 提交一次下载计数增量（非阻塞）。缓冲满时丢弃以保护热路径。
// channel 用于区分渠道：download_count 统计全渠道，download_count_web 只累加 web 渠道，
// 供 Web 端「热门下载」榜单按 web 口径排序（FTP/WebDAV/OpenAPI 的下载不进入该榜单）。
func SubmitDownloadCountIncrement(fullPath, channel string) {
	if fullPath == "" {
		return
	}
	r := countRec
	if r == nil {
		return
	}
	select {
	case r.ch <- downloadCountIncrement{path: fullPath, channel: channel}:
	default:
		utils.Warn("下载计数缓冲已满，丢弃一条计数", utils.String("fullPath", fullPath))
	}
}

// StopDownloadCountRecorder 停止记录器并排空未落库计数（进程退出/热重启前调用）。
// 超过 downloadCountDrainTimeout 仍未排空则放弃等待，避免 DB 卡顿拖住关闭流程。
func StopDownloadCountRecorder() {
	countRecLock.Lock()
	r := countRec
	if r == nil {
		countRecLock.Unlock()
		return
	}
	countRec = nil
	close(r.done)
	countRecLock.Unlock()

	if !utils.WaitGroupTimeout(&r.wg, downloadCountDrainTimeout) {
		utils.Warn("下载计数记录器排空超时，放弃等待",
			utils.Int("timeout_seconds", int(downloadCountDrainTimeout/time.Second)))
	}
}

func (r *downloadCountRecorder) worker() {
	defer r.wg.Done()
	ticker := time.NewTicker(DownloadCountFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case inc := <-r.ch:
			r.accumulate(inc)
			if r.pendingSize() >= DownloadCountMaxPending {
				r.flush()
			}
		case <-ticker.C:
			r.flush()
		case <-r.done:
			// 停止：先刷新已累计，再排空通道中尚未累计的增量，最后再刷新一次
			r.drainAll()
			return
		}
	}
}

// accumulate 累加一条增量（同时维护全渠道与 web 渠道计数）
func (r *downloadCountRecorder) accumulate(inc downloadCountIncrement) {
	r.mu.Lock()
	p := r.pending[inc.path]
	if p == nil {
		p = &downloadCountPending{}
		r.pending[inc.path] = p
	}
	p.total++
	if inc.channel == models.ChannelWeb {
		p.web++
	}
	r.mu.Unlock()
}

func (r *downloadCountRecorder) pendingSize() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// drainAll 停止时耗尽所有已排队与已累计增量（须在 worker 内调用）
func (r *downloadCountRecorder) drainAll() {
	for {
		select {
		case inc := <-r.ch:
			r.accumulate(inc)
		default:
			r.flush()
			return
		}
	}
}

// flush 把当前累计的计数批量落库。
// 同一路径同时维护 download_count（全渠道）与 download_count_web（仅 web 渠道）。
func (r *downloadCountRecorder) flush() {
	r.mu.Lock()
	if len(r.pending) == 0 {
		r.mu.Unlock()
		return
	}
	type agg struct {
		path  string
		total int
		web   int
	}
	rows := make([]agg, 0, len(r.pending))
	for p, n := range r.pending {
		rows = append(rows, agg{path: p, total: n.total, web: n.web})
	}
	r.pending = make(map[string]*downloadCountPending, len(rows))
	r.mu.Unlock()

	table := models.FileRecordPublic{}.TableName()
	sqlArgs := make([]interface{}, 0)

	for i := 0; i < len(rows); i += downloadCountBatchSize {
		end := i + downloadCountBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		sub := rows[i:end]

		// 拼两个 CASE 分支：全渠道增量 + web 渠道增量（后者仅 web>0 的路径参与）。
		caseSQL := "UPDATE " + table + " SET download_count = download_count + CASE full_path"
		sqlArgs = sqlArgs[:0]
		paths := make([]string, len(sub))
		for j, rw := range sub {
			caseSQL += " WHEN ? THEN ?"
			sqlArgs = append(sqlArgs, rw.path, rw.total)
			paths[j] = rw.path
		}
		caseSQL += " END"
		if hasWeb := func() bool {
			for _, rw := range sub {
				if rw.web > 0 {
					return true
				}
			}
			return false
		}(); hasWeb {
			caseSQL += ", download_count_web = download_count_web + CASE full_path"
			for _, rw := range sub {
				if rw.web == 0 {
					continue
				}
				caseSQL += " WHEN ? THEN ?"
				sqlArgs = append(sqlArgs, rw.path, rw.web)
			}
			// ELSE 0：非 web 路径不参与该 CASE，缺少 ELSE 会得到 NULL 并触发 NOT NULL 约束
			caseSQL += " ELSE 0 END"
		}
		caseSQL += " WHERE full_path IN (?) AND status = ?"
		sqlArgs = append(sqlArgs, paths, models.FileStatusActive)

		if err := r.db.Exec(caseSQL, sqlArgs...).Error; err != nil {
			utils.Error("批量更新文件下载次数失败", utils.Int("rows", len(sub)), utils.Err(err))
		}
	}
}
