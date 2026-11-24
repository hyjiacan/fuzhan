package services

import (
	"net/http/httptest"
	"testing"
	"time"

	"fuzhan/internal/models"
	"fuzhan/pkg/jwt"

	"github.com/gin-gonic/gin"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

// initRefreshTestJWT 初始化 JWT 密钥，并在测试结束后恢复全局密钥，避免影响其它用例。
func initRefreshTestJWT(t *testing.T) {
	t.Helper()
	prev := jwt.GetJWTSecret()
	if err := jwt.InitJWTSecret(); err != nil {
		t.Fatalf("初始化 JWT 密钥失败: %v", err)
	}
	t.Cleanup(func() {
		if len(prev) > 0 {
			jwt.UpdateJWTSecret(prev)
		}
	})
}

// newRefreshTestContext 构造带指定上下文值的 gin 上下文（无条件携带 Authorization 头）。
func newRefreshTestContext(uuid string, claims *jwt.Claims) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/v1/web/protected/test", nil)
	c.Set("userUUID", uuid)
	if claims != nil {
		c.Set("tokenClaims", claims)
	}
	return c
}

// newRefreshTestClaims 构造指定剩余有效期的 claims。
func newRefreshTestClaims(uuid, username, role string, disabled bool, ttl time.Duration) *jwt.Claims {
	return &jwt.Claims{
		UUID:     uuid,
		Username: username,
		Role:     role,
		Disabled: disabled,
		RegisteredClaims: jwtlib.RegisteredClaims{
			ExpiresAt: jwtlib.NewNumericDate(time.Now().Add(ttl)),
		},
	}
}

// countQueries 注册查询计数回调，返回计数值指针；用于断言是否需要查库。
func countQueries(t *testing.T, db *gorm.DB) *int {
	t.Helper()
	count := 0
	err := db.Callback().Query().Before("gorm:query").Register("test:count_refresh_queries", func(*gorm.DB) {
		count++
	})
	if err != nil {
		t.Fatalf("注册查询计数回调失败: %v", err)
	}
	return &count
}

// TestRefreshTokenIfNeeded_NotNearExpiry 距过期仍超过 30 分钟时不刷新，也不查库。
func TestRefreshTokenIfNeeded_NotNearExpiry(t *testing.T) {
	initRefreshTestJWT(t)
	db := setupAuthTestDB(t)
	user := models.User{UUID: "uuid-refresh-far", Username: "refresh_far", Role: "user"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	queries := countQueries(t, db)

	svc := NewAuthService(db)
	c := newRefreshTestContext(user.UUID, newRefreshTestClaims(user.UUID, user.Username, user.Role, user.Disabled, 2*time.Hour))

	token, err := svc.RefreshTokenIfNeeded(c)
	if err != nil {
		t.Fatalf("未到刷新点不应返回错误: %v", err)
	}
	if token != "" {
		t.Errorf("未到刷新点不应返回新令牌，实际 %q", token)
	}
	if *queries != 0 {
		t.Errorf("未到刷新点不应查库，实际查询 %d 次", *queries)
	}
}

// TestRefreshTokenIfNeeded_NearExpiry 距过期不足 30 分钟时签发新令牌，字段与库中一致。
func TestRefreshTokenIfNeeded_NearExpiry(t *testing.T) {
	initRefreshTestJWT(t)
	db := setupAuthTestDB(t)
	user := models.User{UUID: "uuid-refresh-near", Username: "refresh_near", Role: "admin", Disabled: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}

	svc := NewAuthService(db)
	c := newRefreshTestContext(user.UUID, newRefreshTestClaims(user.UUID, user.Username, user.Role, user.Disabled, 5*time.Minute))

	token, err := svc.RefreshTokenIfNeeded(c)
	if err != nil {
		t.Fatalf("刷新令牌失败: %v", err)
	}
	if token == "" {
		t.Fatal("临近过期应返回新令牌")
	}

	claims, err := jwt.ParseJWT(token)
	if err != nil {
		t.Fatalf("新令牌解析失败: %v", err)
	}
	if claims.UUID != user.UUID || claims.Username != user.Username {
		t.Errorf("新令牌用户信息不一致: uuid=%s username=%s", claims.UUID, claims.Username)
	}
	if claims.Role != user.Role {
		t.Errorf("新令牌 role 不一致: got %q want %q", claims.Role, user.Role)
	}
	if claims.Disabled != user.Disabled {
		t.Errorf("新令牌 disabled 不一致: got %v want %v", claims.Disabled, user.Disabled)
	}
}

// TestRefreshTokenIfNeeded_NoClaims 上下文缺少 tokenClaims 时安全返回空串，不 panic、不查库。
func TestRefreshTokenIfNeeded_NoClaims(t *testing.T) {
	initRefreshTestJWT(t)
	db := setupAuthTestDB(t)
	user := models.User{UUID: "uuid-refresh-noclaims", Username: "refresh_noclaims", Role: "user"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	queries := countQueries(t, db)

	svc := NewAuthService(db)
	c := newRefreshTestContext(user.UUID, nil)
	// 即使请求头带有效令牌，也不应回退重新解析
	validToken, err := jwt.GenerateJWTWithExpiry(user.UUID, user.Username, user.Role, user.Disabled, time.Minute)
	if err != nil {
		t.Fatalf("生成测试令牌失败: %v", err)
	}
	c.Request.Header.Set("Authorization", "Bearer "+validToken)

	token, err := svc.RefreshTokenIfNeeded(c)
	if err != nil {
		t.Fatalf("缺少 claims 不应返回错误: %v", err)
	}
	if token != "" {
		t.Errorf("缺少 claims 不应返回新令牌，实际 %q", token)
	}
	if *queries != 0 {
		t.Errorf("缺少 claims 不应查库，实际查询 %d 次", *queries)
	}
}

// TestRefreshTokenIfNeeded_UsesContextClaims 请求头为无关/过期令牌时仍按上下文 claims 刷新，
// 证明没有重新解析 Authorization 头。
func TestRefreshTokenIfNeeded_UsesContextClaims(t *testing.T) {
	initRefreshTestJWT(t)
	db := setupAuthTestDB(t)
	user := models.User{UUID: "uuid-refresh-reuse", Username: "refresh_reuse", Role: "user"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}

	svc := NewAuthService(db)
	c := newRefreshTestContext(user.UUID, newRefreshTestClaims(user.UUID, user.Username, user.Role, user.Disabled, 5*time.Minute))

	// 请求头放一个已过期的无关令牌：若回退重新解析必然失败
	expiredToken, err := jwt.GenerateJWTWithExpiry("uuid-other", "other_user", "user", false, -time.Hour)
	if err != nil {
		t.Fatalf("生成过期令牌失败: %v", err)
	}
	c.Request.Header.Set("Authorization", "Bearer "+expiredToken)

	token, err := svc.RefreshTokenIfNeeded(c)
	if err != nil {
		t.Fatalf("刷新令牌失败: %v", err)
	}
	if token == "" {
		t.Fatal("应复用上下文 claims 并返回新令牌")
	}
	claims, err := jwt.ParseJWT(token)
	if err != nil {
		t.Fatalf("新令牌解析失败: %v", err)
	}
	if claims.UUID != user.UUID {
		t.Errorf("新令牌应基于上下文用户签发，实际 uuid=%s", claims.UUID)
	}
}
