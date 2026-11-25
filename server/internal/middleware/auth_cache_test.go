package middleware

import (
	"fmt"
	"testing"

	"fuzhan/internal/utils"
)

// 禁用状态缓存：写入后可命中，主动失效后立即不命中
func TestUserStatusCache_SetInvalidate(t *testing.T) {
	const uuid = "cache-test-user"
	userDisabledCache.set(uuid, true)
	if disabled, cached := userDisabledCache.isDisabled(uuid); !cached || !disabled {
		t.Fatalf("写入后应命中禁用状态: disabled=%v cached=%v", disabled, cached)
	}

	InvalidateUserDisabledCache(uuid)
	if _, cached := userDisabledCache.isDisabled(uuid); cached {
		t.Fatal("失效后不应命中缓存")
	}
}

// 缓存必须是有限容量，避免海量用户/伪造 uuid 打满内存
func TestUserStatusCache_Bounded(t *testing.T) {
	const total = utils.DefaultBoundedCacheMaxEntries + 200
	for i := 0; i < total; i++ {
		userDisabledCache.set(fmt.Sprintf("bounded-test-%d", i), false)
	}
	if got := userDisabledCache.cache.Len(); got > utils.DefaultBoundedCacheMaxEntries {
		t.Fatalf("缓存条目数超过上限: %d", got)
	}
}
