package online

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestTrackerConcurrentRecordAndSnapshot 验证 Record 与 Snapshot 并发执行时无数据竞争。
func TestTrackerConcurrentRecordAndSnapshot(t *testing.T) {
	tracker := NewTracker()
	now := time.Now()

	var recordWG sync.WaitGroup
	for g := 0; g < 8; g++ {
		recordWG.Add(1)
		go func(g int) {
			defer recordWG.Done()
			for i := 0; i < 2000; i++ {
				ip := fmt.Sprintf("10.%d.%d.%d", g, i/256, i%256)
				tracker.Record(ip, "race-test", now.Add(time.Duration(i)*time.Millisecond))
			}
		}(g)
	}

	done := make(chan struct{})
	var snapshotWG sync.WaitGroup
	snapshotWG.Add(1)
	go func() {
		defer snapshotWG.Done()
		for {
			select {
			case <-done:
				return
			default:
				_ = tracker.Snapshot(now)
			}
		}
	}()

	recordWG.Wait()
	close(done)
	snapshotWG.Wait()

	if got := tracker.Snapshot(now); len(got) == 0 {
		t.Fatalf("期望快照包含在线条目，实际为空")
	}
}
