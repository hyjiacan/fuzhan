package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// ErrInvalidAllowedPaths 允许路径配置非法（客户端错误）
var ErrInvalidAllowedPaths = errors.New("允许路径配置非法")

// ErrInvalidAllowedIPs 来源 IP 限制配置非法（客户端错误）
var ErrInvalidAllowedIPs = errors.New("来源 IP 配置非法")

// apiKeyCacheEntry 一次成功的 API Key 校验结果缓存
type apiKeyCacheEntry struct {
	id           uint
	keyID        string
	name         string
	userID       uint
	scopes       string
	allowedPaths string
	allowedIPs   string
}

// ApiKeyIdentity 校验通过的 API Key 身份信息
type ApiKeyIdentity struct {
	ID           uint   // api_keys.id（审计关联用）
	KeyID        string // Key 公开标识（审计用，非敏感）
	Name         string // Key 名称快照（审计用）
	UserID       uint
	Scopes       string
	AllowedPaths string // 换行分隔的允许路径；空表示所有路径
	AllowedIPs   string // 换行分隔的允许来源 IP/CIDR；空表示不限制来源
}

// ApiKeyService API Key 管理服务
type ApiKeyService struct {
	db *gorm.DB

	// 校验结果 TTL 缓存：ValidateApiKey 每次做 bcrypt（cost 10，约几十 ms）。
	// 缓存成功结果可显著提升 OpenAPI 认证吞吐，短 TTL 兼顾密钥禁用/过期及时性。
	// 缓存有界（5000 条），超限淘汰 + 惰性清理，避免大量不同密钥打满内存。
	cache    *utils.BoundedCache[string, apiKeyCacheEntry]
	cacheTTL time.Duration

	// last_used_at 写节流：避免每个请求都异步起 goroutine 更新，高并发下产生无界协程。
	touchMu   sync.Mutex
	lastTouch map[uint]time.Time
	touchTTL  time.Duration
}

// NewApiKeyService 创建 API Key 服务
func NewApiKeyService(db *gorm.DB) *ApiKeyService {
	return &ApiKeyService{
		db: db,
		cache: utils.NewBoundedCache[string, apiKeyCacheEntry](
			utils.DefaultBoundedCacheMaxEntries, utils.DefaultBoundedCacheSweepInterval),
		cacheTTL:  60 * time.Second,
		lastTouch: make(map[uint]time.Time),
		touchTTL:  5 * time.Minute,
	}
}

// CreateApiKeyRequest 创建 API Key 请求
type CreateApiKeyRequest struct {
	Name         string `json:"name" binding:"required,max=128"`
	UserID       uint   `json:"user_id" binding:"required"`
	Scopes       string `json:"scopes"`
	AllowedPaths string `json:"allowed_paths"` // 允许操作的公开目录路径（换行/逗号分隔，空或 * 表示所有）
	AllowedIPs   string `json:"allowed_ips"`   // 允许调用的来源 IP / CIDR（换行/逗号分隔，空或 * 表示不限制）
	ExpiresIn    int    `json:"expires_in"`    // 过期时间（秒），0 表示永不过期
}

// CreateApiKeyResponse 创建 API Key 响应
type CreateApiKeyResponse struct {
	ApiKey models.ApiKey `json:"api_key"`
	RawKey string        `json:"raw_key,omitempty"` // 创建时返回明文密钥（仅一次）
}

// CreateApiKey 创建新的 API Key
func (s *ApiKeyService) CreateApiKey(req CreateApiKeyRequest) (*CreateApiKeyResponse, error) {
	keyID := generateKeyID()
	rawKey := generateRawKey()

	// 使用 bcrypt 对密钥进行密码学安全哈希存储
	hashedKey, err := hashApiKey(rawKey)
	if err != nil {
		utils.Error("创建 API Key 失败: 哈希错误", utils.String("name", req.Name), utils.Err(err))
		return nil, fmt.Errorf("创建 API Key 失败: %w", err)
	}

	now := utils.Now()
	var expiresAt *time.Time
	if req.ExpiresIn > 0 {
		t := now.Add(time.Duration(req.ExpiresIn) * time.Second)
		expiresAt = &t
	}

	// 设置默认 scope，并校验/规范化权限范围（拒绝未定义或仅内部可用的 scope）
	scopes := req.Scopes
	if scopes == "" {
		scopes = models.ScopeOpenAPIReader
	}
	scopes, err = normalizeScopes(scopes)
	if err != nil {
		return nil, err
	}

	// 规范化允许操作路径：空 / * 表示所有公开目录；非法路径直接拒绝。
	allowedPaths, err := models.NormalizeAllowedPaths(req.AllowedPaths)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAllowedPaths, err)
	}

	// 规范化来源 IP 限制：空 / * 表示不限制；非法 IP 直接拒绝。
	allowedIPs, err := models.NormalizeAllowedIPs(req.AllowedIPs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAllowedIPs, err)
	}

	apiKey := models.ApiKey{
		KeyID:        keyID,
		ApiKey:       hashedKey,
		Name:         req.Name,
		UserID:       req.UserID,
		Scopes:       scopes,
		AllowedPaths: allowedPaths,
		AllowedIPs:   allowedIPs,
		Status:       "active",
		ExpiresAt:    expiresAt,
	}

	if err := s.db.Create(&apiKey).Error; err != nil {
		utils.Error("创建 API Key 失败", utils.String("name", req.Name), utils.Int("user_id", int(req.UserID)), utils.Err(err))
		return nil, fmt.Errorf("创建 API Key 失败: %w", err)
	}

	utils.Info("创建 API Key 成功", utils.String("name", req.Name), utils.String("key_id", keyID), utils.Int("user_id", int(req.UserID)),
		utils.String("scopes", scopes), utils.String("allowed_paths", allowedPaths), utils.String("allowed_ips", allowedIPs))
	return &CreateApiKeyResponse{
		ApiKey: apiKey,
		RawKey: fmt.Sprintf("%s:%s", keyID, rawKey), // keyID:rawKey 格式
	}, nil
}

// normalizeScopes 校验并规范化逗号分隔的 scope 列表：去重、去空白，
// 仅允许管理接口可授予的 scope（拒绝 admin、* 等内部/通配权限）。
func normalizeScopes(scopes string) (string, error) {
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	for _, s := range strings.Split(scopes, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !models.IsGrantableScope(s) {
			return "", fmt.Errorf("不支持的权限范围: %s", s)
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return "", fmt.Errorf("权限范围不能为空")
	}
	return strings.Join(out, ","), nil
}

// ValidateApiKey 验证 API Key 并返回身份信息（用户、scope、允许路径）。
// clientIP 为请求来源 IP；Key 配置了来源限制时，不匹配即返回错误（fail-closed）。
func (s *ApiKeyService) ValidateApiKey(rawKey, clientIP string) (*ApiKeyIdentity, error) {
	// 格式: keyID:rawSecret (keyID 为 8 字符 hex，rawSecret 为 64 字符 hex，加上冒号共 73 字符)
	if len(rawKey) < 73 || !strings.Contains(rawKey, ":") {
		utils.Warn("API Key 认证失败: 无效的格式", utils.String("key_length", fmt.Sprintf("%d", len(rawKey))))
		return nil, fmt.Errorf("无效的 API Key 格式")
	}

	// 命中缓存直接返回，跳过 bcrypt 与查库（TTL 由 BoundedCache 惰性判定）
	if e, ok := s.cache.Get(rawKey); ok {
		if !models.AllowsIP(e.allowedIPs, clientIP) {
			utils.Warn("API Key 认证失败: 来源 IP 不在允许范围内", utils.String("client_ip", clientIP))
			return nil, fmt.Errorf("来源 IP 不在允许范围内")
		}
		return &ApiKeyIdentity{ID: e.id, KeyID: e.keyID, Name: e.name, UserID: e.userID, Scopes: e.scopes, AllowedPaths: e.allowedPaths, AllowedIPs: e.allowedIPs}, nil
	}

	// 分离 keyID 和 secret
	parts := strings.SplitN(rawKey, ":", 2)
	if len(parts) != 2 {
		utils.Warn("API Key 认证失败: 格式错误（缺少分隔符）")
		return nil, fmt.Errorf("无效的 API Key 格式")
	}
	keyID := parts[0]
	secret := parts[1]

	// 根据 keyID 查找
	var key models.ApiKey
	if err := s.db.Where("key_id = ? AND status = ?", keyID, "active").First(&key).Error; err != nil {
		utils.Warn("API Key 认证失败: Key 无效或已禁用", utils.String("key_id", keyID))
		return nil, fmt.Errorf("API Key 无效或已过期")
	}

	// 检查是否过期
	if key.ExpiresAt != nil && key.ExpiresAt.Before(utils.Now()) {
		utils.Warn("API Key 认证失败: Key 已过期", utils.String("key_id", keyID), zap.Time("expired_at", *key.ExpiresAt))
		return nil, fmt.Errorf("API Key 已过期")
	}

	// 使用 bcrypt 验证哈希
	if err := bcrypt.CompareHashAndPassword([]byte(key.ApiKey), []byte(secret)); err != nil {
		utils.Warn("API Key 认证失败: 密钥不匹配", utils.String("key_id", keyID))
		return nil, fmt.Errorf("API Key 无效")
	}

	// 校验来源 IP：Key 配置了限制时，来源不匹配直接拒绝（fail-closed）
	if !models.AllowsIP(key.AllowedIPs, clientIP) {
		utils.Warn("API Key 认证失败: 来源 IP 不在允许范围内", utils.String("key_id", keyID),
			utils.String("client_ip", clientIP), utils.String("allowed_ips", key.AllowedIPs))
		return nil, fmt.Errorf("来源 IP 不在允许范围内")
	}

	// 更新最后使用时间（节流异步：仅当距上次更新超过 touchTTL 才起协程写库）
	s.touchMu.Lock()
	needsTouch := true
	if last, ok := s.lastTouch[key.ID]; ok && time.Since(last) < s.touchTTL {
		needsTouch = false
	} else {
		s.lastTouch[key.ID] = utils.Now()
	}
	s.touchMu.Unlock()
	if needsTouch {
		go func(kid uint, kID string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			now := utils.Now()
			if err := s.db.WithContext(ctx).Model(&models.ApiKey{}).Where("id = ?", kid).
				Update("last_used_at", &now).Error; err != nil {
				utils.Warn("更新 API Key 最后使用时间失败", utils.String("key_id", kID), utils.Err(err))
			}
		}(key.ID, keyID)
	}

	// 缓存成功结果（原 TTL 保持 60s 不变）
	s.cache.Set(rawKey, apiKeyCacheEntry{
		id: key.ID, keyID: key.KeyID, name: key.Name, userID: key.UserID,
		scopes: key.Scopes, allowedPaths: key.AllowedPaths, allowedIPs: key.AllowedIPs,
	}, s.cacheTTL)

	utils.Info("API Key 认证成功", utils.String("key_id", keyID), utils.String("scopes", key.Scopes),
		utils.String("allowed_paths", key.AllowedPaths), utils.String("allowed_ips", key.AllowedIPs), utils.Int("user_id", int(key.UserID)))
	return &ApiKeyIdentity{ID: key.ID, KeyID: key.KeyID, Name: key.Name, UserID: key.UserID, Scopes: key.Scopes,
		AllowedPaths: key.AllowedPaths, AllowedIPs: key.AllowedIPs}, nil
}

// UpdateApiKeyRequest 编辑 API Key 请求（仅更新提供的字段，nil 表示保持不变）
type UpdateApiKeyRequest struct {
	Name         *string `json:"name" binding:"omitempty,max=128"`
	Scopes       *string `json:"scopes"`
	AllowedPaths *string `json:"allowed_paths"` // 空或 * 表示所有路径
	AllowedIPs   *string `json:"allowed_ips"`   // 空或 * 表示不限制来源
	ExpiresIn    *int    `json:"expires_in"`    // 过期时间（秒），0 表示永不过期
}

// UpdateApiKey 编辑 API Key 的可变属性，并清除其校验缓存，使修改对新请求立即生效。
func (s *ApiKeyService) UpdateApiKey(id uint, req UpdateApiKeyRequest) (*models.ApiKey, error) {
	var key models.ApiKey
	if err := s.db.First(&key, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			utils.Warn("编辑 API Key 失败: Key 不存在", utils.Int("id", int(id)))
			return nil, fmt.Errorf("API Key 不存在: %d", id)
		}
		return nil, err
	}

	updates := make(map[string]interface{}, 5)
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, fmt.Errorf("名称不能为空")
		}
		updates["name"] = name
	}
	if req.Scopes != nil {
		scopes, err := normalizeScopes(*req.Scopes)
		if err != nil {
			return nil, err
		}
		updates["scopes"] = scopes
	}
	if req.AllowedPaths != nil {
		allowedPaths, err := models.NormalizeAllowedPaths(*req.AllowedPaths)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAllowedPaths, err)
		}
		updates["allowed_paths"] = allowedPaths
	}
	if req.AllowedIPs != nil {
		allowedIPs, err := models.NormalizeAllowedIPs(*req.AllowedIPs)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAllowedIPs, err)
		}
		updates["allowed_ips"] = allowedIPs
	}
	if req.ExpiresIn != nil {
		if *req.ExpiresIn > 0 {
			t := utils.Now().Add(time.Duration(*req.ExpiresIn) * time.Second)
			updates["expires_at"] = &t
		} else {
			updates["expires_at"] = nil
		}
	}

	if len(updates) == 0 {
		return &key, nil
	}

	if err := s.db.Model(&models.ApiKey{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		utils.Error("编辑 API Key 失败", utils.Int("id", int(id)), utils.Err(err))
		return nil, fmt.Errorf("编辑 API Key 失败: %w", err)
	}

	// 失效校验缓存：否则最长 60s 内仍按旧权限/旧来源限制放行
	s.invalidateCache(id)

	updated, err := s.GetApiKey(id)
	if err != nil {
		return nil, err
	}

	utils.Info("编辑 API Key 成功", utils.Int("id", int(id)), utils.String("name", updated.Name),
		utils.String("scopes", updated.Scopes), utils.String("allowed_paths", updated.AllowedPaths),
		utils.String("allowed_ips", updated.AllowedIPs))
	return updated, nil
}

// invalidateCache 清除指定 API Key 的全部校验结果缓存。
func (s *ApiKeyService) invalidateCache(id uint) {
	s.cache.DeleteIf(func(_ string, e apiKeyCacheEntry) bool { return e.id == id })
}

// ListApiKeys 分页查询 API Key 列表
func (s *ApiKeyService) ListApiKeys(page, pageSize int) ([]models.ApiKey, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}

	var total int64
	if err := s.db.Model(&models.ApiKey{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * pageSize
	var keys []models.ApiKey
	if err := s.db.Order("created_at DESC").
		Offset(offset).Limit(pageSize).
		Find(&keys).Error; err != nil {
		return nil, 0, err
	}

	if keys == nil {
		keys = make([]models.ApiKey, 0)
	}
	return keys, total, nil
}

// GetApiKey 获取单个 API Key
func (s *ApiKeyService) GetApiKey(id uint) (*models.ApiKey, error) {
	var key models.ApiKey
	if err := s.db.First(&key, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("API Key 不存在: %d", id)
		}
		return nil, err
	}
	return &key, nil
}

// UpdateApiKeyStatus 更新 API Key 状态（启用/禁用）
func (s *ApiKeyService) UpdateApiKeyStatus(id uint, status string) error {
	if status != "active" && status != "disabled" {
		utils.Warn("更新 API Key 状态失败: 无效的状态值", utils.Int("id", int(id)), utils.String("status", status))
		return fmt.Errorf("无效的状态值: %s", status)
	}

	result := s.db.Model(&models.ApiKey{}).Where("id = ?", id).
		Update("status", status)
	if result.Error != nil {
		utils.Error("更新 API Key 状态失败", utils.Int("id", int(id)), utils.Err(result.Error))
		return result.Error
	}
	if result.RowsAffected == 0 {
		utils.Warn("更新 API Key 状态失败: Key 不存在", utils.Int("id", int(id)))
		return fmt.Errorf("API Key 不存在: %d", id)
	}

	// 禁用需立即生效：清除该 Key 的校验缓存，避免旧 TTL 内仍放行
	s.invalidateCache(id)

	utils.Info("更新 API Key 状态成功", utils.Int("id", int(id)), utils.String("status", status))
	return nil
}

// DeleteApiKey 删除 API Key
func (s *ApiKeyService) DeleteApiKey(id uint) error {
	result := s.db.Delete(&models.ApiKey{}, id)
	if result.Error != nil {
		utils.Error("删除 API Key 失败", utils.Int("id", int(id)), utils.Err(result.Error))
		return result.Error
	}
	if result.RowsAffected == 0 {
		utils.Warn("删除 API Key 失败: Key 不存在", utils.Int("id", int(id)))
		return fmt.Errorf("API Key 不存在: %d", id)
	}

	// 删除需立即生效：清除该 Key 的校验缓存
	s.invalidateCache(id)

	utils.Info("删除 API Key 成功", utils.Int("id", int(id)))
	return nil
}

// GetUserApiKeys 查询用户的所有 API Key
func (s *ApiKeyService) GetUserApiKeys(userID uint) ([]models.ApiKey, error) {
	var keys []models.ApiKey
	if err := s.db.Where("user_id = ?", userID).
		Order("created_at DESC").Find(&keys).Error; err != nil {
		return nil, err
	}
	if keys == nil {
		keys = make([]models.ApiKey, 0)
	}
	return keys, nil
}

// generateKeyID 生成唯一 Key ID
func generateKeyID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		utils.Fatal("生成 Key ID 失败: crypto/rand.Read", utils.Err(err))
	}
	return "ak_" + hex.EncodeToString(b)[:28]
}

// generateRawKey 生成原始密钥
func generateRawKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		utils.Fatal("生成 API Key 失败: crypto/rand.Read", utils.Err(err))
	}
	return hex.EncodeToString(b)
}

// hashApiKey 使用 bcrypt 对 API Key 进行密码学安全哈希
func hashApiKey(key string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(key), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("哈希 API Key 失败: %w", err)
	}
	return string(hash), nil
}
