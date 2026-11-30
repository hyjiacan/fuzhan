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
				tracker.Record(ip, "race-test", "web", now.Add(time.Duration(i)*time.Millisecond))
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

// TestTrackerChannelAccumulate 验证同一 IP 多渠道访问时渠道被累积，
// 且快照按固定顺序返回渠道名。
func TestTrackerChannelAccumulate(t *testing.T) {
	tracker := NewTracker()
	now := time.Now()
	ip := "192.168.1.10"

	tracker.Record(ip, "ua", "web", now)
	tracker.Record(ip, "ua", "openapi", now)
	tracker.Record(ip, "ua", "webdav", now)
	tracker.Record(ip, "ua", "web", now)

	snap := tracker.Snapshot(now)
	if len(snap) != 1 {
		t.Fatalf("期望 1 条在线记录，实际 %d", len(snap))
	}
	got := snap[0].Channels
	want := []string{"web", "webdav", "openapi"}
	if len(got) != len(want) {
		t.Fatalf("期望渠道 %v，实际 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("期望渠道 %v，实际 %v", want, got)
		}
	}
}
