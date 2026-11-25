package utils

import (
	"sync"
	"testing"
	"time"
)

func TestBoundedCache_GetSetDelete(t *testing.T) {
	c := NewBoundedCache[string, int](10, time.Minute)
	c.Set("a", 1, time.Minute)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("Get(a) = %v, %v; want 1, true", v, ok)
	}
	c.Delete("a")
	if _, ok := c.Get("a"); ok {
		t.Fatal("删除后不应命中")
	}
}

// 过期条目在 Get 时应被惰性删除且不返回旧值
func TestBoundedCache_ExpireOnGet(t *testing.T) {
	c := NewBoundedCache[string, int](10, time.Minute)
	c.Set("a", 1, 10*time.Millisecond)
	time.Sleep(20 * time.Millisecond)

	if _, ok := c.Get("a"); ok {
		t.Fatal("过期条目不应命中")
	}
	if c.Len() != 0 {
		t.Fatalf("过期条目应被惰性删除，Len = %d", c.Len())
	}
}

// 超过 maxEntries 后条目数不超过上限，未过期条目仍可命中
func TestBoundedCache_MaxEntries(t *testing.T) {
	c := NewBoundedCache[int, int](10, time.Minute)
	for i := 0; i < 50; i++ {
		c.Set(i, i, time.Minute)
	}
	if got := c.Len(); got > 10 {
		t.Fatalf("条目数超过上限: %d", got)
	}
	// 最后一次写入必然保留（最近写入不会被淘汰）
	if v, ok := c.Get(49); !ok || v != 49 {
		t.Fatalf("最新写入的条目应可命中: %v, %v", v, ok)
	}
}

// 超限时优先淘汰过期项，未过期项保留
func TestBoundedCache_EvictPrefersExpired(t *testing.T) {
	c := NewBoundedCache[string, int](10, time.Minute)
	for i := 0; i < 5; i++ {
		c.Set("expired-"+string(rune('a'+i)), i, 10*time.Millisecond)
	}
	for i := 0; i < 5; i++ {
		c.Set("alive-"+string(rune('a'+i)), i, time.Minute)
	}
	time.Sleep(20 * time.Millisecond)

	// 触发超限写入
	c.Set("new", 1, time.Minute)
	if c.Len() > 10 {
		t.Fatalf("超限淘汰后条目数 = %d", c.Len())
	}
	for i := 0; i < 5; i++ {
		key := "alive-" + string(rune('a'+i))
		if _, ok := c.Get(key); !ok {
			t.Fatalf("未过期条目 %s 不应被淘汰", key)
		}
	}
}

// Sweep 可增量清理过期项（用于外部周期 worker）
func TestBoundedCache_Sweep(t *testing.T) {
	c := NewBoundedCache[int, int](100, time.Minute)
	for i := 0; i < 10; i++ {
		c.Set(i, i, 10*time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	c.Sweep()
	if c.Len() != 0 {
		t.Fatalf("Sweep 后应清理全部过期项，Len = %d", c.Len())
	}
}

// 并发读写不应出现竞态（配合 -race 使用）
func TestBoundedCache_Concurrent(t *testing.T) {
	c := NewBoundedCache[int, int](100, time.Minute)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				c.Set(base+i, i, time.Minute)
				c.Get(base + i)
			}
		}(g * 500)
	}
	wg.Wait()
	if c.Len() > 100 {
		t.Fatalf("并发写入后条目数超过上限: %d", c.Len())
	}
}
