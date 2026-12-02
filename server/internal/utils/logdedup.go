package utils

import (
	"sync"
	"time"
)

// LogDedupEntry 合并行在内存中的状态（同一窗口内同一签名共享）
type LogDedupEntry struct {
	// RowID 已落库行的主键（0 表示尚未插入）
	RowID uint
	// Repeat 已累计的重复次数
	Repeat int64
	// SumMs 已累计的耗时之和（毫秒），用于计算合并后的平均耗时
	SumMs int64
	// LastSeen 最近一次发生时间
	LastSeen time.Time
	// RequestID 最近一次请求 ID（便于与文件日志关联）
	RequestID string
}

// LogDedupCache 数据库日志的窗口合并缓存：合并键 -> 已落库行状态。
//
// 写入器用它在"同一窗口内相同签名"的记录上做「累加到同一行」而不是逐条插入：
// 首次出现插入一行，后续命中直接按主键更新计数，把高频调用的写放大降到
// 「每个窗口一行 + 每秒一次更新」的量级。
//
// 有界：条目数达到上限时按比例淘汰约 1/4 条目（不是整体清空），不丢日志——
// 被淘汰的键重新出现时会走「插入冲突 → 按合并键累加」的回退路径并重新接管缓存，
// 内存不会无界增长；只淘汰一小部分是为了避免整体清空让该窗口剩余时间
// 所有分组同时退化为冲突回退。
type LogDedupCache struct {
	mu      sync.Mutex
	max     int
	entries map[string]LogDedupEntry
}

// NewLogDedupCache 创建窗口合并缓存；max <= 0 时使用默认上限。
func NewLogDedupCache(max int) *LogDedupCache {
	if max <= 0 {
		max = 4096
	}
	return &LogDedupCache{max: max, entries: make(map[string]LogDedupEntry)}
}

// Get 读取合并键对应的行状态
func (c *LogDedupCache) Get(key string) (LogDedupEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	return e, ok
}

// Put 写入行状态；条目数达到上限时先按比例淘汰一部分条目再写入。
//
// 同一合并键保持单调：窗口内 Repeat 只增不减，若已有条目的 Repeat 更大，
// 则整条保留已有条目（含 SumMs/LastSeen/RequestID）。原因是「插入成功后的
// 缓存回填」可能晚于「回退路径的回填」，后者读的是库里累加后的行状态，
// 直接覆盖会把计数写小，导致后续的覆盖式更新把 repeat_count 改低。
func (c *LogDedupCache) Put(key string, e LogDedupEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		if old.Repeat > e.Repeat {
			return
		}
		c.entries[key] = e
		return
	}
	if len(c.entries) >= c.max {
		c.evictLocked()
	}
	c.entries[key] = e
}

// evictLocked 淘汰约 1/4 条目（调用方必须已持有 c.mu）。
//
// 不做整体清空：整体清空会让该窗口剩余时间所有分组同时走「插入冲突 → 回退累加」，
// 把写放大集中到唯一约束冲突上；只淘汰一小部分可以把影响限制在局部。
func (c *LogDedupCache) evictLocked() {
	// 目标保留数；max >= 1 时必然小于 max，从而至少腾出 1 个位置
	target := c.max * 3 / 4
	// Go 允许遍历中删除，这里最多删到只剩 target 条
	for k := range c.entries {
		if len(c.entries) <= target {
			break
		}
		delete(c.entries, k)
	}
}

// Len 当前缓存条目数（仅用于观测/测试）
func (c *LogDedupCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
