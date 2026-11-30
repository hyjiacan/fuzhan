package utils

import (
	"sync"
	"time"
)

// 有界缓存默认参数：条目上限与清理周期。
// 清理周期只控制「多久扫一批过期项」，不改变各调用方写入时传入的 TTL 语义。
const (
	DefaultBoundedCacheMaxEntries    = 5000
	DefaultBoundedCacheSweepInterval = 5 * time.Minute
)

// 单次清理/淘汰的扫描上限，避免在持有锁时遍历大表阻塞请求。
const (
	boundedCacheSweepBatch = 128
	boundedCacheEvictScan  = 256
)

// boundedCacheEntry 一条缓存记录。
// expireAt 为零值表示永不过期。
type boundedCacheEntry[V any] struct {
	value    V
	expireAt time.Time
	seq      uint64 // 写入序号，用于超限时近似淘汰最旧条目
}

// BoundedCache 泛型有界缓存：
//   - Get 命中时惰性删除已过期条目；
//   - Set 后条目数超过 maxEntries 时优先淘汰过期项，其次淘汰最旧/随机项；
//   - 不启动后台 goroutine，清理通过写入路径上的惰性 Sweep 或外部调用 Sweep 完成。
//
// 因此调用方无需在关闭链路里额外 Stop；若外部有周期 worker，可直接调用 Sweep。
type BoundedCache[K comparable, V any] struct {
	mu      sync.RWMutex
	entries map[K]boundedCacheEntry[V]

	maxEntries    int
	sweepInterval time.Duration
	lastSweep     time.Time
	seq           uint64
}

// NewBoundedCache 创建有界缓存；maxEntries/sweepInterval 非正时使用默认值。
func NewBoundedCache[K comparable, V any](maxEntries int, sweepInterval time.Duration) *BoundedCache[K, V] {
	if maxEntries <= 0 {
		maxEntries = DefaultBoundedCacheMaxEntries
	}
	if sweepInterval <= 0 {
		sweepInterval = DefaultBoundedCacheSweepInterval
	}
	return &BoundedCache[K, V]{
		entries:       make(map[K]boundedCacheEntry[V]),
		maxEntries:    maxEntries,
		sweepInterval: sweepInterval,
		lastSweep:     time.Now(),
	}
}

// Get 读取缓存。条目不存在或已过期时返回零值与 false；过期条目会被惰性删除。
func (c *BoundedCache[K, V]) Get(key K) (V, bool) {
	now := time.Now()

	c.mu.RLock()
	e, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		var zero V
		return zero, false
	}
	if e.expireAt.IsZero() || now.Before(e.expireAt) {
		return e.value, true
	}

	// 过期：升级为写锁后复核再删除，避免误删并发写入的新值
	c.mu.Lock()
	if cur, exists := c.entries[key]; exists && !cur.expireAt.IsZero() && !now.Before(cur.expireAt) {
		delete(c.entries, key)
	}
	c.mu.Unlock()

	var zero V
	return zero, false
}

// Set 写入缓存。ttl<=0 表示永不过期；写入后若超过容量上限会立即淘汰。
func (c *BoundedCache[K, V]) Set(key K, value V, ttl time.Duration) {
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	c.seq++
	var expireAt time.Time
	if ttl > 0 {
		expireAt = now.Add(ttl)
	}
	c.entries[key] = boundedCacheEntry[V]{value: value, expireAt: expireAt, seq: c.seq}

	if len(c.entries) > c.maxEntries {
		c.evictLocked(now)
	}
	c.maybeSweepLocked(now)
}

// Delete 删除指定键。
func (c *BoundedCache[K, V]) Delete(key K) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

// DeleteIf 删除满足条件的条目并返回删除数量，用于按值维度失效缓存
// （例如某个 API Key 被修改/禁用后，清除其全部校验结果）。
func (c *BoundedCache[K, V]) DeleteIf(pred func(K, V) bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := 0
	for k, e := range c.entries {
		if pred(k, e.value) {
			delete(c.entries, k)
			removed++
		}
	}
	return removed
}

// Len 返回当前条目数（包含尚未被清理的过期项）。
func (c *BoundedCache[K, V]) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// Sweep 增量清理一批过期条目，可由外部周期 worker 调用；不启动 goroutine。
func (c *BoundedCache[K, V]) Sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.lastSweep = now
	c.sweepLocked(now, boundedCacheSweepBatch)
}

// sweepLocked 扫描至多 limit 个条目并删除其中过期项。调用方需持有写锁。
func (c *BoundedCache[K, V]) sweepLocked(now time.Time, limit int) {
	scanned := 0
	for k, e := range c.entries {
		if scanned >= limit {
			return
		}
		scanned++
		if !e.expireAt.IsZero() && !now.Before(e.expireAt) {
			delete(c.entries, k)
		}
	}
}

// evictLocked 在超过容量上限时淘汰条目：先删过期项，仍超限则淘汰扫描样本中最旧的条目。
func (c *BoundedCache[K, V]) evictLocked(now time.Time) {
	scanned := 0
	for k, e := range c.entries {
		if scanned >= boundedCacheEvictScan || len(c.entries) <= c.maxEntries {
			break
		}
		scanned++
		if !e.expireAt.IsZero() && !now.Before(e.expireAt) {
			delete(c.entries, k)
		}
	}

	for len(c.entries) > c.maxEntries {
		var victim K
		found := false
		var oldest uint64
		scanned = 0
		for k, e := range c.entries {
			if scanned >= boundedCacheEvictScan {
				break
			}
			scanned++
			if !found || e.seq < oldest {
				victim = k
				oldest = e.seq
				found = true
			}
		}
		if !found {
			return
		}
		delete(c.entries, victim)
	}
}

// maybeSweepLocked 距上次清理超过 sweepInterval 时清理一批。调用方需持有写锁。
func (c *BoundedCache[K, V]) maybeSweepLocked(now time.Time) {
	if now.Sub(c.lastSweep) < c.sweepInterval {
		return
	}
	c.lastSweep = now
	c.sweepLocked(now, boundedCacheSweepBatch)
}
