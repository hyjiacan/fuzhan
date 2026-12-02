package models

import (
	"crypto/sha1"
	"encoding/hex"
	"strconv"
	"time"
)

// LogDedupWindow 数据库日志（API Key 调用审计 / 安全事件）的重复合并窗口。
//
// 同一窗口内签名完全一致的记录只保留一行：重复次数累加到 repeat_count，
// last_seen_at 记录最后一次发生时间。高频场景（OpenAPI/MCP 轮询调用、
// 扫描/爆破造成的同质安全事件）可把明细行数压缩 1~2 个数量级。
//
// 窗口按整分钟对齐（Unix 秒整除以窗口长度），跨窗口自然分成两行，
// 既保留分钟级时间分辨率，又不依赖任何进程内状态（多 worker / 重启都安全）。
const LogDedupWindow = time.Minute

// logDedupBucket 返回时间所在的合并窗口序号（Unix 秒按窗口长度对齐）
func logDedupBucket(t time.Time) int64 {
	return t.Unix() / int64(LogDedupWindow/time.Second)
}

// logDedupKey 计算合并键：签名各段以 0 字节分隔后取 SHA-1，并附加窗口序号。
// 附加窗口序号使「同签名不同窗口」得到不同的键，从而可以对该列建唯一索引。
func logDedupKey(parts []string, t time.Time) string {
	h := sha1.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	h.Write([]byte(strconv.FormatInt(logDedupBucket(t), 10)))
	return hex.EncodeToString(h.Sum(nil))
}
