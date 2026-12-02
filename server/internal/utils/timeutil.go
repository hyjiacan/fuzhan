package utils

import (
	"sync"
	"time"
)

// Now 返回统一的当前时间（UTC）。
// 项目内所有写入数据库/持久化的时间字段，均应通过本函数获取时间戳，
// 保证全链路采用同一时区（UTC）存储，避免本地时区与 UTC 混用。
func Now() time.Time {
	return time.Now().UTC()
}

// WaitGroupTimeout 等待 wg 归零，最多等待 timeout，返回是否在超时前完成。
// 用于进程退出/热重启的收尾排空：排空是尽力而为，不能让底层 DB 卡顿无限期拖住关闭流程。
func WaitGroupTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
