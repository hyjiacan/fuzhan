package webdav

import (
	"container/list"
	"context"
	"encoding/base64"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"fuzhan/internal/accessguard"
	"fuzhan/internal/appconfig"
	"fuzhan/internal/constants"
	"fuzhan/internal/models"
	xxh3pkg "fuzhan/pkg/xxh3"
	"github.com/gin-gonic/gin"
)

// markWebDAVGuard 在 WebDAV 中间件拒绝请求前打上下文标记，
// 供全局审计中间件入库安全事件时正确归一 guard=webdav（而非缺省 auth）。
func markWebDAVGuard(c *gin.Context) {
	c.Set(string(constants.ContextKeySecurityGuard), models.GuardWebDAV)
}

// UserAuthenticator verifies a username/password and returns the user's UUID
// and whether the user is disabled. Return err for invalid credentials.
type UserAuthenticator func(username, password string) (userUUID string, disabled bool, err error)

// contextKey is used for storing values in request contexts.
type contextKey string

const (
	// ContextKeyUserUUID is the context key for the authenticated user's UUID.
	ContextKeyUserUUID contextKey = "webdav_user_uuid"

	// ContextKeyClientIP is the context key for the client IP address.
	ContextKeyClientIP contextKey = "access_client_ip"

	// ContextKeyMethod is the context key for the HTTP method.
	ContextKeyMethod contextKey = "access_method"
)

// authCacheEntry holds a cached authentication result.
type authCacheEntry struct {
	userUUID  string
	disabled  bool
	expiresAt time.Time
	elem      *list.Element // LRU 位置（最近使用在队首）
}

// authCache 认证结果的 TTL + LRU 缓存（取代原来的「满了随机淘汰」）。
// Key 为 "username:password" 的 xxh3 摘要，避免明文密码留在内存。
// 并发访问频繁但单次操作极短（纯内存），因此用单把互斥锁即可。
type authCache struct {
	mu      sync.Mutex
	entries map[string]*authCacheEntry
	lru     *list.List // 队首 = 最近使用
	ttl     time.Duration
	maxSize int
}

func newAuthCache(ttl time.Duration, maxSize int) *authCache {
	if maxSize <= 0 {
		maxSize = 1
	}
	return &authCache{
		entries: make(map[string]*authCacheEntry),
		lru:     list.New(),
		ttl:     ttl,
		maxSize: maxSize,
	}
}

func (c *authCache) get(key string) (*authCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !entry.expiresAt.IsZero() && time.Now().After(entry.expiresAt) {
		c.removeLocked(key)
		return nil, false
	}
	if entry.elem != nil {
		c.lru.MoveToFront(entry.elem)
	}
	return entry, true
}

func (c *authCache) set(key string, entry *authCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Default expiration if not set
	if entry.expiresAt.IsZero() {
		entry.expiresAt = time.Now().Add(c.ttl)
	}
	if exist, ok := c.entries[key]; ok {
		exist.userUUID = entry.userUUID
		exist.disabled = entry.disabled
		exist.expiresAt = entry.expiresAt
		if exist.elem != nil {
			c.lru.MoveToFront(exist.elem)
		}
		return
	}
	entry.elem = c.lru.PushFront(key)
	c.entries[key] = entry
	// 超限时淘汰最久未使用的条目
	for len(c.entries) > c.maxSize {
		c.evictOldestLocked()
	}
}

// removeLocked 删除条目并同步 LRU 链表；调用方需持有锁。
func (c *authCache) removeLocked(key string) {
	entry, ok := c.entries[key]
	if !ok {
		return
	}
	if entry.elem != nil {
		c.lru.Remove(entry.elem)
	}
	delete(c.entries, key)
}

// evictOldestLocked 淘汰队尾（最久未使用）条目；调用方需持有锁。
func (c *authCache) evictOldestLocked() {
	back := c.lru.Back()
	if back == nil {
		return
	}
	key, _ := back.Value.(string)
	c.removeLocked(key)
}

// deleteByUser 删除某用户的全部认证缓存（用户被禁用/删除时调用）；
// 遍历上限为 maxSize，仅在管理操作时触发，不影响请求路径。
func (c *authCache) deleteByUser(userUUID string) {
	if userUUID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if e.userUUID == userUUID {
			c.removeLocked(k)
		}
	}
}

// globalAuthCache is the shared authentication cache for WebDAV Basic Auth.
// 容量提升到 10000：大团队/多客户端批量挂载时不再频繁淘汰导致反复 bcrypt。
var globalAuthCache = newAuthCache(5*time.Minute, 10000)

// InvalidateUserAuthCache 清除指定用户的 WebDAV 认证缓存，
// 使用户禁用/删除后立即对后续 Basic Auth 生效（无需等待 5 分钟 TTL）。
func InvalidateUserAuthCache(userUUID string) {
	globalAuthCache.deleteByUser(userUUID)
}

// BasicAuthMiddleware returns a Gin middleware that authenticates requests
// using HTTP Basic Authentication. The authenticator function is called to
// verify credentials against the user database.
func BasicAuthMiddleware(authenticate UserAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		userUUID, err := authenticateRequest(c.Request, authenticate)
		if err != nil {
			markWebDAVGuard(c)
			c.Header("WWW-Authenticate", `Basic realm="WebDAV Private Storage"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		// Store user UUID in request context for the PrivateFileSystem
		ctx := context.WithValue(c.Request.Context(), ContextKeyUserUUID, userUUID)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// OptionalBasicAuthMiddleware returns a Gin middleware that optionally authenticates
// requests using HTTP Basic Authentication. If no credentials are provided, the request
// proceeds as anonymous (userUUID = ""). Invalid credentials still return 401.
func OptionalBasicAuthMiddleware(authenticate UserAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Store client IP for operation recording
		clientIP := c.ClientIP()
		ctx := context.WithValue(c.Request.Context(), ContextKeyClientIP, clientIP)
		ctx = context.WithValue(ctx, ContextKeyMethod, c.Request.Method)

		// 失败锁定预检：该 IP 触发过 Basic Auth 失败锁定（M3）则直接拒绝
		if accessguard.IsLocked(accessguard.SCOPE_WEBDAV, clientIP) {
			markWebDAVGuard(c)
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "访问过于频繁，请稍后再试"})
			return
		}

		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			// No credentials → anonymous
			ctx = context.WithValue(ctx, ContextKeyUserUUID, "")
			c.Request = c.Request.WithContext(ctx)
			c.Next()
			return
		}

		userUUID, err := authenticateRequest(c.Request, authenticate)
		if err != nil {
			// Invalid credentials → 401，并累计失败（达到阈值即锁定该 IP）
			accessguard.Fail(accessguard.SCOPE_WEBDAV, clientIP)
			markWebDAVGuard(c)
			c.Header("WWW-Authenticate", `Basic realm="WebDAV"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}

		ctx = context.WithValue(ctx, ContextKeyUserUUID, userUUID)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// RequireLoginMiddleware 在开启「强制登录」后拒绝匿名 WebDAV 请求，
// 使 WebDAV 与 Web 侧行为一致：公开目录也必须先登录才能访问。
// 必须置于 OptionalBasicAuthMiddleware 之后，以便读取已认证的用户 UUID。
// 拒绝时按 RFC 7235 返回 401 + WWW-Authenticate，保证 Windows 资源管理器 / Finder /
// rclone 等客户端能弹出认证框（而不是收到 302 或 JSON 后行为异常）。
func RequireLoginMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !appconfig.GlobalConfig.Account.RequireLogin {
			c.Next()
			return
		}
		if uuid, _ := c.Request.Context().Value(ContextKeyUserUUID).(string); uuid != "" {
			c.Next()
			return
		}
		markWebDAVGuard(c)
		c.Header("WWW-Authenticate", `Basic realm="WebDAV"`)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "强制登录已开启，请使用账号密码访问 WebDAV"})
	}
}

// authenticateRequest parses the Authorization header and authenticates the user.
func authenticateRequest(r *http.Request, authenticate UserAuthenticator) (string, error) {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		return "", errUnauthorized
	}

	username, password, err := parseBasicAuth(authHeader)
	if err != nil {
		return "", errUnauthorized
	}

	// Check cache first (hashed to avoid storing plaintext passwords)
	cacheKey := cacheKeyHash(username + ":" + password)
	if entry, ok := globalAuthCache.get(cacheKey); ok {
		if entry.disabled {
			return "", errAccountDisabled
		}
		return entry.userUUID, nil
	}

	// Authenticate against database
	userUUID, disabled, err := authenticateWithLimit(authenticate, username, password)
	if err != nil {
		return "", errUnauthorized
	}

	// Cache the result
	globalAuthCache.set(cacheKey, &authCacheEntry{
		userUUID:  userUUID,
		disabled:  disabled,
		expiresAt: time.Now().Add(5 * time.Minute),
	})

	if disabled {
		return "", errAccountDisabled
	}

	return userUUID, nil
}

// bcryptSem 限制同时执行的密码校验（bcrypt）数量，容量为 CPU 核数。
// 大量并发首次认证时排队执行，避免 CPU 被 bcrypt 打满造成全站长尾；命中缓存的请求不经过信号量。
var bcryptSem = make(chan struct{}, bcryptConcurrency())

func bcryptConcurrency() int {
	n := runtime.NumCPU()
	if n < 1 {
		n = 1
	}
	return n
}

// authenticateWithLimit 在信号量内执行一次密码校验（含 bcrypt），保证并发上限。
func authenticateWithLimit(authenticate UserAuthenticator, username, password string) (string, bool, error) {
	bcryptSem <- struct{}{}
	defer func() { <-bcryptSem }()
	return authenticate(username, password)
}

// parseBasicAuth parses an HTTP Basic Authentication header.
func parseBasicAuth(authHeader string) (username, password string, err error) {
	if !strings.HasPrefix(authHeader, "Basic ") {
		return "", "", errUnauthorized
	}

	payload, err := base64.StdEncoding.DecodeString(authHeader[6:])
	if err != nil {
		return "", "", errUnauthorized
	}

	pair := string(payload)
	colon := strings.IndexByte(pair, ':')
	if colon < 0 {
		return "", "", errUnauthorized
	}

	return pair[:colon], pair[colon+1:], nil
}

// cacheKeyHash returns the xxh3 hex digest of a string for cache key.
func cacheKeyHash(s string) string {
	return xxh3pkg.HashString(s)
}

var errUnauthorized = &authError{"未授权访问"}
var errAccountDisabled = &authError{"账户已被禁用"}

type authError struct {
	message string
}

func (e *authError) Error() string {
	return e.message
}

var _ error = (*authError)(nil)
