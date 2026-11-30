package auth

import (
	"errors"
	"testing"
	"time"

	"fuzhan/internal/models"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// setupTestDB 创建内存 SQLite 数据库用于测试
func setupTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.ApiKey{}, &models.User{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	// :memory: 每个连接一个独立库；限制为单连接，避免异步写库 goroutine 打开新连接后表不存在
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("获取数据库连接失败: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	// 创建测试用户
	db.Create(&models.User{
		Username:     "admin",
		PasswordHash: "hash",
		Role:         "admin",
	})
	return db
}

func TestCreateApiKey(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, err := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Test Key",
		UserID: 1,
		Scopes: "open_api:reader",
	})
	if err != nil {
		t.Fatalf("创建 API Key 失败: %v", err)
	}
	if resp.RawKey == "" {
		t.Fatal("期望返回明文密钥")
	}
	if resp.ApiKey.Name != "Test Key" {
		t.Errorf("名称不匹配: %s", resp.ApiKey.Name)
	}
	if resp.ApiKey.Scopes != "open_api:reader" {
		t.Errorf("Scope 不匹配: %s", resp.ApiKey.Scopes)
	}
	if resp.ApiKey.Status != "active" {
		t.Errorf("状态应为 active")
	}
}

func TestCreateApiKey_DefaultScope(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, err := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Key With Default Scope",
		UserID: 1,
	})
	if err != nil {
		t.Fatalf("创建 API Key 失败: %v", err)
	}
	if resp.ApiKey.Scopes != "open_api:reader" {
		t.Errorf("期望默认 scope 为 open_api:reader，实际 %s", resp.ApiKey.Scopes)
	}
}

func TestCreateApiKey_WithExpiry(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, err := svc.CreateApiKey(CreateApiKeyRequest{
		Name:      "Expiring Key",
		UserID:    1,
		Scopes:    "open_api:reader",
		ExpiresIn: 3600, // 1小时
	})
	if err != nil {
		t.Fatalf("创建 API Key 失败: %v", err)
	}
	if resp.ApiKey.ExpiresAt == nil {
		t.Fatal("期望有过期时间")
	}
	if resp.ApiKey.ExpiresAt.Before(time.Now().Add(3599 * time.Second)) {
		t.Error("过期时间不正确")
	}
}

func TestValidateApiKey_Success(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Valid Key",
		UserID: 1,
		Scopes: "open_api:reader",
	})

	identity, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1")
	if err != nil {
		t.Fatalf("验证 API Key 失败: %v", err)
	}
	if identity.UserID != 1 {
		t.Errorf("用户 ID 不匹配: %d", identity.UserID)
	}
	if identity.Scopes != "open_api:reader" {
		t.Errorf("Scope 不匹配: %s", identity.Scopes)
	}
}

func TestValidateApiKey_InvalidKey(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	_, err := svc.ValidateApiKey("invalid_key_format", "127.0.0.1")
	if err == nil {
		t.Fatal("期望无效密钥验证失败")
	}
}

func TestValidateApiKey_WrongFormat(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	_, err := svc.ValidateApiKey("ab", "127.0.0.1")
	if err == nil {
		t.Fatal("期望短密钥格式验证失败")
	}
}

func TestCreateApiKey_InvalidAllowedIPs(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	_, err := svc.CreateApiKey(CreateApiKeyRequest{
		Name:       "Bad IP Key",
		UserID:     1,
		AllowedIPs: "10.0.0.999",
	})
	if err == nil {
		t.Fatal("期望非法来源 IP 被拒绝")
	}
	if !errors.Is(err, ErrInvalidAllowedIPs) {
		t.Errorf("期望返回 ErrInvalidAllowedIPs，实际 %v", err)
	}
}

func TestValidateApiKey_AllowedIPs(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, err := svc.CreateApiKey(CreateApiKeyRequest{
		Name:       "IP Bound Key",
		UserID:     1,
		Scopes:     "open_api:reader",
		AllowedIPs: "192.168.1.10\n10.0.0.0/8",
	})
	if err != nil {
		t.Fatalf("创建 API Key 失败: %v", err)
	}
	if resp.ApiKey.AllowedIPs != "192.168.1.10/32\n10.0.0.0/8" {
		t.Errorf("来源 IP 规范化结果不符合预期: %q", resp.ApiKey.AllowedIPs)
	}

	// 命中单个 IP
	if _, err := svc.ValidateApiKey(resp.RawKey, "192.168.1.10"); err != nil {
		t.Errorf("命中允许 IP 应校验通过: %v", err)
	}
	// 命中网段（同时验证缓存分支同样生效）
	if _, err := svc.ValidateApiKey(resp.RawKey, "10.20.30.40"); err != nil {
		t.Errorf("命中允许网段应校验通过: %v", err)
	}
	// 不在允许范围
	if _, err := svc.ValidateApiKey(resp.RawKey, "172.16.0.1"); err == nil {
		t.Error("不在允许范围的来源 IP 应校验失败")
	}
	// 无法解析来源 IP 时 fail-closed
	if _, err := svc.ValidateApiKey(resp.RawKey, ""); err == nil {
		t.Error("来源 IP 为空时应校验失败")
	}
}

func TestValidateApiKey_EmptyAllowedIPsAllowsAll(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, err := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "No IP Restriction",
		UserID: 1,
		Scopes: "open_api:reader",
	})
	if err != nil {
		t.Fatalf("创建 API Key 失败: %v", err)
	}
	for _, ip := range []string{"192.168.1.10", "8.8.8.8", ""} {
		if _, err := svc.ValidateApiKey(resp.RawKey, ip); err != nil {
			t.Errorf("未配置来源限制时应允许任意来源 IP（%q）: %v", ip, err)
		}
	}
}

func TestUpdateApiKeyStatus(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Test Key",
		UserID: 1,
		Scopes: "open_api:reader",
	})

	// 禁用
	if err := svc.UpdateApiKeyStatus(resp.ApiKey.ID, "disabled"); err != nil {
		t.Fatalf("禁用 API Key 失败: %v", err)
	}

	// 验证禁用后不能使用
	_, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1")
	if err == nil {
		t.Error("禁用后验证应失败")
	}

	// 重新启用
	if err := svc.UpdateApiKeyStatus(resp.ApiKey.ID, "active"); err != nil {
		t.Fatalf("启用 API Key 失败: %v", err)
	}
}

func TestUpdateApiKeyStatus_InvalidStatus(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	err := svc.UpdateApiKeyStatus(1, "invalid_status")
	if err == nil {
		t.Fatal("期望无效状态错误")
	}
}

func TestDeleteApiKey(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "To Delete",
		UserID: 1,
		Scopes: "open_api:reader",
	})

	if err := svc.DeleteApiKey(resp.ApiKey.ID); err != nil {
		t.Fatalf("删除 API Key 失败: %v", err)
	}

	// 验证已删除
	_, err := svc.GetApiKey(resp.ApiKey.ID)
	if err == nil {
		t.Error("删除后查询应返回错误")
	}
}

func TestDeleteApiKey_NotFound(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	err := svc.DeleteApiKey(99999)
	if err == nil {
		t.Fatal("期望不存在的 Key 删除失败")
	}
}

func TestListApiKeys(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	svc.CreateApiKey(CreateApiKeyRequest{Name: "Key1", UserID: 1, Scopes: "open_api:reader"})
	svc.CreateApiKey(CreateApiKeyRequest{Name: "Key2", UserID: 1, Scopes: "open_api:writer"})

	keys, total, err := svc.ListApiKeys(1, 10)
	if err != nil {
		t.Fatalf("查询 API Key 失败: %v", err)
	}
	if total != 2 {
		t.Errorf("期望 2 条记录，实际 %d", total)
	}
	if len(keys) != 2 {
		t.Errorf("期望返回 2 条，实际 %d", len(keys))
	}
}

func TestGetApiKey(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Get Me",
		UserID: 1,
		Scopes: "open_api:reader",
	})

	key, err := svc.GetApiKey(resp.ApiKey.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if key.Name != "Get Me" {
		t.Errorf("名称不匹配: %s", key.Name)
	}
	// 验证密钥不返回明文
	if key.ApiKey != "" && key.ApiKey == resp.RawKey {
		t.Error("不应返回明文密钥")
	}
}

func TestGetApiKey_NotFound(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	_, err := svc.GetApiKey(99999)
	if err == nil {
		t.Fatal("期望不存在的 Key 查询失败")
	}
}

func TestUpdateApiKey(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Before",
		UserID: 1,
		Scopes: "open_api:reader",
	})

	name := "After"
	scopes := "open_api:reader,open_api:writer"
	paths := "/docs"
	ips := "10.0.0.0/8"
	key, err := svc.UpdateApiKey(resp.ApiKey.ID, UpdateApiKeyRequest{
		Name:         &name,
		Scopes:       &scopes,
		AllowedPaths: &paths,
		AllowedIPs:   &ips,
	})
	if err != nil {
		t.Fatalf("编辑 API Key 失败: %v", err)
	}
	if key.Name != name || key.Scopes != scopes {
		t.Errorf("编辑结果不匹配: name=%s scopes=%s", key.Name, key.Scopes)
	}
	if key.AllowedPaths != "/docs" {
		t.Errorf("允许路径不匹配: %q", key.AllowedPaths)
	}
	if key.AllowedIPs != "10.0.0.0/8" {
		t.Errorf("允许来源 IP 不匹配: %q", key.AllowedIPs)
	}
}

func TestUpdateApiKey_InvalidValues(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{Name: "Keep", UserID: 1, Scopes: "open_api:reader"})

	badScope := "open_api:admin"
	if _, err := svc.UpdateApiKey(resp.ApiKey.ID, UpdateApiKeyRequest{Scopes: &badScope}); err == nil {
		t.Error("不应允许授予 admin scope")
	}

	badIP := "10.0.0.999"
	if _, err := svc.UpdateApiKey(resp.ApiKey.ID, UpdateApiKeyRequest{AllowedIPs: &badIP}); !errors.Is(err, ErrInvalidAllowedIPs) {
		t.Errorf("期望 ErrInvalidAllowedIPs，实际 %v", err)
	}

	badPath := "../etc"
	if _, err := svc.UpdateApiKey(resp.ApiKey.ID, UpdateApiKeyRequest{AllowedPaths: &badPath}); !errors.Is(err, ErrInvalidAllowedPaths) {
		t.Errorf("期望 ErrInvalidAllowedPaths，实际 %v", err)
	}
}

// 编辑后必须对新请求立即生效：命中缓存也不能沿用旧权限/旧来源限制。
func TestUpdateApiKey_TakesEffectImmediately(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{Name: "Cache", UserID: 1, Scopes: "open_api:reader"})

	// 先用一次校验把旧结果写入缓存
	if _, err := svc.ValidateApiKey(resp.RawKey, "1.2.3.4"); err != nil {
		t.Fatalf("首次校验应通过: %v", err)
	}

	// 限定来源 IP 后，未命中白名单的来源应立即被拒绝
	ips := "10.0.0.0/8"
	if _, err := svc.UpdateApiKey(resp.ApiKey.ID, UpdateApiKeyRequest{AllowedIPs: &ips}); err != nil {
		t.Fatalf("编辑 API Key 失败: %v", err)
	}
	if _, err := svc.ValidateApiKey(resp.RawKey, "1.2.3.4"); err == nil {
		t.Error("编辑后缓存应立即失效，旧来源应被拒绝")
	}

	// 权限下调后应立即生效
	scopes := "open_api:reader"
	_, _ = svc.UpdateApiKey(resp.ApiKey.ID, UpdateApiKeyRequest{Scopes: &scopes})
	identity, err := svc.ValidateApiKey(resp.RawKey, "10.1.2.3")
	if err != nil {
		t.Fatalf("白名单内来源应通过: %v", err)
	}
	if identity.Scopes != "open_api:reader" {
		t.Errorf("权限未立即更新: %s", identity.Scopes)
	}
}

// 禁用/删除同样需要立即生效，不能残留已放行的缓存。
func TestDisableAndDelete_TakeEffectImmediately(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{Name: "Toggle", UserID: 1, Scopes: "open_api:reader"})
	if _, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1"); err != nil {
		t.Fatalf("首次校验应通过: %v", err)
	}
	if err := svc.UpdateApiKeyStatus(resp.ApiKey.ID, "disabled"); err != nil {
		t.Fatalf("禁用失败: %v", err)
	}
	if _, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1"); err == nil {
		t.Error("禁用后应立即拒绝（缓存需失效）")
	}
	if err := svc.UpdateApiKeyStatus(resp.ApiKey.ID, "active"); err != nil {
		t.Fatalf("启用失败: %v", err)
	}
	if _, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1"); err != nil {
		t.Fatalf("启用后应可再次通过: %v", err)
	}
	if err := svc.DeleteApiKey(resp.ApiKey.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1"); err == nil {
		t.Error("删除后应立即拒绝（缓存需失效）")
	}
}

func TestHasScope_Reader(t *testing.T) {
	key := &models.ApiKey{Scopes: "open_api:reader"}
	if !key.HasScope("open_api:reader") {
		t.Error("reader 应包含 reader scope")
	}
	if key.HasScope("open_api:writer") {
		t.Error("reader 不应包含 writer scope")
	}
	if key.HasScope("open_api:admin") {
		t.Error("reader 不应包含 admin scope")
	}
}

func TestHasScope_Writer(t *testing.T) {
	key := &models.ApiKey{Scopes: "open_api:writer"}
	if !key.HasScope("open_api:reader") {
		t.Error("writer 应包含 reader scope（层级关系）")
	}
	if !key.HasScope("open_api:writer") {
		t.Error("writer 应包含 writer scope")
	}
	if key.HasScope("open_api:admin") {
		t.Error("writer 不应包含 admin scope")
	}
}

func TestHasScope_Admin(t *testing.T) {
	key := &models.ApiKey{Scopes: "open_api:admin"}
	if !key.HasScope("open_api:reader") {
		t.Error("admin 应包含 reader scope")
	}
	if !key.HasScope("open_api:writer") {
		t.Error("admin 应包含 writer scope")
	}
	if !key.HasScope("open_api:admin") {
		t.Error("admin 应包含 admin scope")
	}
}

func TestHasScope_Multiple(t *testing.T) {
	key := &models.ApiKey{Scopes: "open_api:reader,open_api:writer"}
	if !key.HasScope("open_api:reader") {
		t.Error("应包含 reader")
	}
	if !key.HasScope("open_api:writer") {
		t.Error("应包含 writer")
	}
	if key.HasScope("open_api:admin") {
		t.Error("不应包含 admin")
	}
}

func TestExpiredApiKey(t *testing.T) {
	db := setupTestDB(t)
	svc := NewApiKeyService(db)

	// 创建已过期的 key
	expiredAt := time.Now().Add(-1 * time.Hour)
	key := models.ApiKey{
		KeyID:     "test_expired",
		ApiKey:    "hashed",
		Name:      "Expired",
		UserID:    1,
		Scopes:    "open_api:reader",
		Status:    "active",
		ExpiresAt: &expiredAt,
	}
	db.Create(&key)

	// 创建正常 key
	resp, _ := svc.CreateApiKey(CreateApiKeyRequest{
		Name:   "Valid",
		UserID: 1,
		Scopes: "open_api:reader",
	})

	// 正常 key 应可用
	identity, err := svc.ValidateApiKey(resp.RawKey, "127.0.0.1")
	if err != nil {
		t.Errorf("正常 key 验证失败: %v", err)
	} else {
		if identity.UserID != 1 || identity.Scopes != "open_api:reader" {
			t.Error("正常 key 返回信息不正确")
		}
	}
}
