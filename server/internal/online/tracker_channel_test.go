package online

import (
	"reflect"
	"testing"
	"time"

	"fuzhan/internal/constants"
)

// TestTrackerChannelCLI 验证 CLI 渠道能被记录并在快照中展开为 "cli"。
func TestTrackerChannelCLI(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	tracker := NewTracker()

	tracker.Record("1.1.1.1", "ua", constants.ChannelCLI, now)

	snaps := tracker.Snapshot(now.Add(time.Second))
	if len(snaps) != 1 {
		t.Fatalf("期望 1 条在线记录，实际 %d", len(snaps))
	}
	if !reflect.DeepEqual(snaps[0].Channels, []string{"cli"}) {
		t.Fatalf("Channels 期望 [cli]，实际 %v", snaps[0].Channels)
	}
}

// TestTrackerChannelOrder 验证同一 IP 多渠道按 channelOrder 顺序展开。
func TestTrackerChannelOrder(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	tracker := NewTracker()

	tracker.Record("2.2.2.2", "ua", constants.ChannelCLI, now)
	tracker.Record("2.2.2.2", "ua", constants.ChannelWeb, now)

	snaps := tracker.Snapshot(now.Add(time.Second))
	if len(snaps) != 1 {
		t.Fatalf("期望 1 条在线记录，实际 %d", len(snaps))
	}
	if !reflect.DeepEqual(snaps[0].Channels, []string{"web", "cli"}) {
		t.Fatalf("Channels 期望 [web cli]，实际 %v", snaps[0].Channels)
	}
}

// TestTrackerChannelUnknown 验证未知渠道返回掩码 0，且不影响在线判定。
func TestTrackerChannelUnknown(t *testing.T) {
	if mask := channelMaskOf("unknown"); mask != 0 {
		t.Fatalf("未知渠道掩码期望 0，实际 %d", mask)
	}

	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	tracker := NewTracker()

	tracker.Record("3.3.3.3", "ua", "unknown", now)

	snaps := tracker.Snapshot(now.Add(time.Second))
	if len(snaps) != 1 {
		t.Fatalf("期望 1 条在线记录，实际 %d", len(snaps))
	}
	if snaps[0].IP != "3.3.3.3" {
		t.Fatalf("IP 期望 3.3.3.3，实际 %s", snaps[0].IP)
	}
	if len(snaps[0].Channels) != 0 {
		t.Fatalf("Channels 期望为空，实际 %v", snaps[0].Channels)
	}
}
