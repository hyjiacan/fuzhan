package admin

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/access/webdav"
	"fuzhan/internal/behavioranalytics"
	"fuzhan/internal/constants"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/online"
	"fuzhan/internal/repositories"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"
	"fuzhan/pkg/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Handler 管理员处理器
type Handler struct {
	adminService *services.AdminService
	db           *gorm.DB
	// analytics 行为分析服务，用于删除操作记录后立即失效统计缓存
	analytics *behavioranalytics.Service
}

// NewHandler 创建管理员处理器
func NewHandler(adminService *services.AdminService, db *gorm.DB, analytics *behavioranalytics.Service) *Handler {
	return &Handler{
		adminService: adminService,
		db:           db,
		analytics:    analytics,
	}
}

// validRecordActions 操作记录支持的记录类型
var validRecordActions = map[string]bool{
	"search":   true,
	"upload":   true,
	"download": true,
	"preview":  true,
	"delete":   true,
}

// invalidateAnalyticsCache 失效行为分析统计缓存（删除操作记录后调用）
func (h *Handler) invalidateAnalyticsCache() {
	if h.analytics != nil {
		h.analytics.InvalidateCache()
	}
}

// OnlineIPs 获取当前在线 IP 列表（依据最近请求判定，与登录无关）
// 采用统一分页模式（page/pageSize + total），与其它管理列表接口保持一致。
func (h *Handler) OnlineIPs(c *gin.Context) {
	now := utils.Now()
	entries := online.Default.Snapshot(now)

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	total := len(entries)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	paged := entries[start:end]

	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"online":               paged,
		"total":                total,
		"page":                 page,
		"page_size":            pageSize,
		"idle_timeout_seconds": int(online.IdleTimeout.Seconds()),
		"server_time":          now.Format(time.RFC3339),
	})
}

// 管理端用户列表过滤参数白名单（非法取值直接返回 400）
var (
	validUserSources = map[string]bool{
		models.AuthSourceLocal:  true,
		models.AuthSourceLDAP:   true,
		models.AuthSourceOAuth2: true,
	}
	validUserCreatedVia = map[string]bool{
		models.CreatedViaSelfRegister: true,
		models.CreatedViaAdminCreate:  true,
		models.CreatedViaLDAPJIT:      true,
		models.CreatedViaOAuth2JIT:    true,
		models.CreatedViaLegacy:       true,
	}
	validIdentityStates = map[string]bool{
		models.IdentityStateOK:               true,
		models.IdentityStateOrphaned:         true,
		models.IdentityStateProviderMismatch: true,
		models.IdentityStateInconsistent:     true,
	}
)

// UsersHandler 处理获取用户列表
func (h *Handler) UsersHandler(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	filter := services.UserListFilter{
		Query:         c.Query("query"),
		Source:        strings.TrimSpace(c.Query("source")),
		CreatedVia:    strings.TrimSpace(c.Query("created_via")),
		IdentityState: strings.TrimSpace(c.Query("identity_state")),
	}

	if filter.Source != "" && !validUserSources[filter.Source] {
		response.HandleBadRequest(c, "source 参数无效，可选值：local、ldap、oauth2", nil)
		return
	}
	if filter.CreatedVia != "" && !validUserCreatedVia[filter.CreatedVia] {
		response.HandleBadRequest(c, "created_via 参数无效，可选值：self_register、admin_create、ldap_jit、oauth2_jit、legacy", nil)
		return
	}
	if filter.IdentityState != "" && !validIdentityStates[filter.IdentityState] {
		response.HandleBadRequest(c, "identity_state 参数无效，可选值：ok、orphaned、provider_mismatch、inconsistent", nil)
		return
	}

	result, err := h.adminService.ListUsers(c.Request.Context(), page, pageSize, filter)
	if err != nil {
		utils.Error("获取用户列表失败", utils.String("query", filter.Query), utils.Err(err))
		response.HandleInternalServerError(c, "获取用户列表失败")
		return
	}

	response.HandleSuccess(c, http.StatusOK, "", result)
}

// CreateUserHandler 处理管理员主动创建用户
func (h *Handler) CreateUserHandler(c *gin.Context) {
	var req struct {
		Username    string `json:"username" binding:"required,min=3,max=32"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password" binding:"required,min=8,max=128"`
		Role        string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.user.create", req.Username, err)
		response.HandleBadRequest(c, "用户名需3-32个字符且密码至少8位", nil)
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	user, err := h.adminService.CreateUser(callerUUID, req.Username, req.DisplayName, req.Password, req.Role)
	if err != nil {
		middleware.LogOperation(c, "admin.user.create", req.Username, err)
		msg := err.Error()
		if strings.Contains(msg, "无权操作") || strings.Contains(msg, "用户名") || strings.Contains(msg, "角色") || strings.Contains(msg, "姓名") {
			response.HandleBadRequest(c, msg, nil)
			return
		}
		response.HandleInternalServerError(c, msg)
		return
	}

	middleware.LogOperation(c, "admin.user.create", req.Username, nil)
	response.HandleSuccess(c, http.StatusCreated, "用户创建成功", gin.H{
		"uuid":         user.UUID,
		"username":     user.Username,
		"display_name": user.DisplayName,
		"role":         user.Role,
	})
}

// ResetPasswordHandler 处理重置用户密码
func (h *Handler) ResetPasswordHandler(c *gin.Context) {
	uuid := c.Param("id")
	if uuid == "" {
		middleware.LogOperation(c, "admin.user.reset_password", uuid, fmt.Errorf("uuid empty"))
		response.HandleBadRequest(c, "用户ID不能为空", nil)
		return
	}

	var req struct {
		NewPassword string `json:"new_password" binding:"required,min=8"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.user.reset_password", uuid, err)
		response.HandleBadRequest(c, "新密码至少8位", nil)
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	if err := h.adminService.ResetPassword(callerUUID, uuid, req.NewPassword); err != nil {
		msg := err.Error()
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			middleware.LogOperation(c, "admin.user.reset_password", uuid, err)
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		if strings.Contains(msg, "不存在") {
			middleware.LogOperation(c, "admin.user.reset_password", uuid, err)
			response.HandleBadRequest(c, msg, nil)
			return
		}
		middleware.LogOperation(c, "admin.user.reset_password", uuid, err)
		response.HandleInternalServerError(c, msg)
		return
	}

	middleware.LogOperation(c, "admin.user.reset_password", uuid, nil)
	response.HandleSuccess(c, http.StatusOK, "密码重置成功", nil)
}

// BindExternalIdentityHandler 处理管理员绑定外部身份
func (h *Handler) BindExternalIdentityHandler(c *gin.Context) {
	uuid := c.Param("id")
	if uuid == "" {
		middleware.LogOperation(c, "admin.user.bind_auth", uuid, fmt.Errorf("uuid empty"))
		response.HandleBadRequest(c, "用户ID不能为空", nil)
		return
	}

	var req struct {
		AuthType     string `json:"auth_type" binding:"required"`
		ExternalID   string `json:"external_id" binding:"required"`
		ExternalName string `json:"external_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.user.bind_auth", uuid, err)
		response.HandleBadRequest(c, "请求参数错误：auth_type 与 external_id 必填", nil)
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	if err := h.adminService.BindExternalIdentity(callerUUID, uuid, req.AuthType, req.ExternalID, req.ExternalName); err != nil {
		middleware.LogOperation(c, "admin.user.bind_auth", uuid, err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("绑定外部身份失败", utils.String("target_uuid", uuid), utils.Err(err))
		response.HandleInternalServerError(c, "绑定外部身份失败")
		return
	}

	middleware.LogOperation(c, "admin.user.bind_auth", uuid, nil)
	response.HandleSuccess(c, http.StatusOK, "外部身份绑定成功", nil)
}

// ConvertUserToLocalHandler 处理将外部认证账号转为本地账号
func (h *Handler) ConvertUserToLocalHandler(c *gin.Context) {
	uuid := c.Param("id")
	if uuid == "" {
		middleware.LogOperation(c, "admin.user.convert_local", uuid, fmt.Errorf("uuid empty"))
		response.HandleBadRequest(c, "用户ID不能为空", nil)
		return
	}

	var req struct {
		NewPassword string `json:"new_password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.user.convert_local", uuid, err)
		response.HandleBadRequest(c, "新密码至少8位", nil)
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	if err := h.adminService.ConvertUserToLocal(callerUUID, uuid, req.NewPassword); err != nil {
		middleware.LogOperation(c, "admin.user.convert_local", uuid, err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("转为本地账号失败", utils.String("target_uuid", uuid), utils.Err(err))
		response.HandleInternalServerError(c, "转为本地账号失败")
		return
	}

	middleware.LogOperation(c, "admin.user.convert_local", uuid, nil)
	response.HandleSuccess(c, http.StatusOK, "已转为本地账号", nil)
}

// maxIdentityConflictBatch 单次批量处理身份冲突的数量上限
const maxIdentityConflictBatch = 200

// IdentityConflictsHandler 处理查询身份冲突列表（默认只返回待处理）
func (h *Handler) IdentityConflictsHandler(c *gin.Context) {
	status := strings.TrimSpace(c.DefaultQuery("status", "pending"))
	switch status {
	case "pending", "resolved", "all":
	default:
		response.HandleBadRequest(c, "status 参数无效，可选值：pending、resolved、all", nil)
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 20
	}

	result, err := h.adminService.ListIdentityConflicts(status, page, pageSize)
	if err != nil {
		utils.Error("获取身份冲突列表失败", utils.Err(err))
		response.HandleInternalServerError(c, "获取身份冲突列表失败")
		return
	}
	response.HandleSuccess(c, http.StatusOK, "", result)
}

// BatchBindIdentityConflictsHandler 处理批量把外部身份绑定到同名本地账号
func (h *Handler) BatchBindIdentityConflictsHandler(c *gin.Context) {
	ids, ok := bindIdentityConflictIDs(c)
	if !ok {
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	results, err := h.adminService.BatchBindIdentityConflicts(callerUUID, ids)
	if err != nil {
		middleware.LogOperation(c, "admin.identity_conflicts.batch_bind", fmt.Sprintf("%d 条", len(ids)), err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("批量绑定外部身份失败", utils.Err(err))
		response.HandleInternalServerError(c, "批量绑定外部身份失败")
		return
	}

	middleware.LogOperation(c, "admin.identity_conflicts.batch_bind", fmt.Sprintf("%d 条", len(ids)), nil)
	response.HandleSuccess(c, http.StatusOK, "处理完成", gin.H{"results": results})
}

// BatchIgnoreIdentityConflictsHandler 处理批量忽略身份冲突
func (h *Handler) BatchIgnoreIdentityConflictsHandler(c *gin.Context) {
	ids, ok := bindIdentityConflictIDs(c)
	if !ok {
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	count, err := h.adminService.BatchIgnoreIdentityConflicts(callerUUID, ids)
	if err != nil {
		middleware.LogOperation(c, "admin.identity_conflicts.batch_ignore", fmt.Sprintf("%d 条", len(ids)), err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("批量忽略身份冲突失败", utils.Err(err))
		response.HandleInternalServerError(c, "批量忽略身份冲突失败")
		return
	}

	middleware.LogOperation(c, "admin.identity_conflicts.batch_ignore", fmt.Sprintf("%d 条", len(ids)), nil)
	response.HandleSuccess(c, http.StatusOK, "已忽略身份冲突", gin.H{"ignored": count})
}

// bindIdentityConflictIDs 解析并校验批量操作的 ids（非空且不超过上限）
func bindIdentityConflictIDs(c *gin.Context) ([]uint, bool) {
	var req struct {
		IDs []uint `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		response.HandleBadRequest(c, "请求参数错误：ids 不能为空", nil)
		return nil, false
	}
	if len(req.IDs) > maxIdentityConflictBatch {
		response.HandleBadRequest(c, fmt.Sprintf("单次最多处理 %d 条身份冲突", maxIdentityConflictBatch), nil)
		return nil, false
	}
	return req.IDs, true
}

// SetUserDisabledHandler 处理禁用/启用用户
func (h *Handler) SetUserDisabledHandler(c *gin.Context) {
	uuid := c.Param("id")
	if uuid == "" {
		middleware.LogOperation(c, "admin.user.set_disabled", uuid, fmt.Errorf("uuid empty"))
		response.HandleBadRequest(c, "用户ID不能为空", nil)
		return
	}

	var req struct {
		Disabled bool `json:"disabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.user.set_disabled", uuid, err)
		response.HandleBadRequest(c, "请求参数错误", nil)
		return
	}

	if err := h.adminService.ToggleUserStatus(uuid, req.Disabled); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "不存在") {
			middleware.LogOperation(c, "admin.user.set_disabled", uuid, err)
			response.HandleBadRequest(c, msg, nil)
			return
		}
		middleware.LogOperation(c, "admin.user.set_disabled", uuid, err)
		response.HandleBadRequest(c, msg, nil)
		return
	}

	msg := "用户已禁用"
	op := "admin.user.disable"
	if !req.Disabled {
		msg = "用户已启用"
		op = "admin.user.enable"
	}
	// 用户状态变更成功：清除禁用状态缓存，使新状态对认证中间件即时生效
	middleware.InvalidateUserDisabledCache(uuid)
	webdav.InvalidateUserAuthCache(uuid)
	middleware.LogOperation(c, op, uuid, nil)
	response.HandleSuccess(c, http.StatusOK, msg, nil)
}

// DeleteUserHandler 处理删除用户
func (h *Handler) DeleteUserHandler(c *gin.Context) {
	uuid := c.Param("id")
	if uuid == "" {
		middleware.LogOperation(c, "admin.user.delete", uuid, fmt.Errorf("uuid empty"))
		response.HandleBadRequest(c, "用户ID不能为空", nil)
		return
	}

	if err := h.adminService.DeleteUser(uuid); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "不存在") {
			middleware.LogOperation(c, "admin.user.delete", uuid, err)
			response.HandleBadRequest(c, msg, nil)
			return
		}
		middleware.LogOperation(c, "admin.user.delete", uuid, err)
		response.HandleBadRequest(c, msg, nil)
		return
	}

	// 用户删除成功：清除禁用状态缓存，避免已被删除的用户在 TTL 内仍被放行
	middleware.InvalidateUserDisabledCache(uuid)
	webdav.InvalidateUserAuthCache(uuid)
	middleware.LogOperation(c, "admin.user.delete", uuid, nil)
	response.HandleSuccess(c, http.StatusOK, "用户已删除", nil)
}

// maxUserBatch 单次批量操作用户的数量上限
const maxUserBatch = 100

// normalizeUserBatchUUIDs 清洗批量用户操作的 uuids：去空白、去重、校验非空与上限
func normalizeUserBatchUUIDs(raw []string) ([]string, string) {
	if len(raw) == 0 {
		return nil, "请求参数错误：uuids 不能为空"
	}
	if len(raw) > maxUserBatch {
		return nil, fmt.Sprintf("单次最多处理 %d 个用户", maxUserBatch)
	}
	// 过滤空值与重复项，避免同一条记录被处理两次
	seen := make(map[string]bool, len(raw))
	uuids := make([]string, 0, len(raw))
	for _, uuid := range raw {
		uuid = strings.TrimSpace(uuid)
		if uuid == "" || seen[uuid] {
			continue
		}
		seen[uuid] = true
		uuids = append(uuids, uuid)
	}
	if len(uuids) == 0 {
		return nil, "请求参数错误：uuids 不能为空"
	}
	return uuids, ""
}

// bindUserBatchUUIDs 解析并校验批量用户操作的 uuids（非空且不超过上限）
func bindUserBatchUUIDs(c *gin.Context) ([]string, bool) {
	var req struct {
		UUIDs []string `json:"uuids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.HandleBadRequest(c, "请求参数错误：uuids 不能为空", nil)
		return nil, false
	}
	uuids, msg := normalizeUserBatchUUIDs(req.UUIDs)
	if msg != "" {
		response.HandleBadRequest(c, msg, nil)
		return nil, false
	}
	return uuids, true
}

// BatchDeleteUsersHandler 处理批量删除用户
func (h *Handler) BatchDeleteUsersHandler(c *gin.Context) {
	uuids, ok := bindUserBatchUUIDs(c)
	if !ok {
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	results, err := h.adminService.BatchDeleteUsers(callerUUID, uuids)
	if err != nil {
		middleware.LogOperation(c, "admin.user.batch_delete", fmt.Sprintf("%d 个", len(uuids)), err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("批量删除用户失败", utils.Err(err))
		response.HandleInternalServerError(c, "批量删除用户失败")
		return
	}

	// 已删除的用户需要清除禁用状态缓存，避免 TTL 内仍被放行
	for _, item := range results {
		if item.Status == "ok" {
			middleware.InvalidateUserDisabledCache(item.UUID)
			webdav.InvalidateUserAuthCache(item.UUID)
		}
	}
	middleware.LogOperation(c, "admin.user.batch_delete", fmt.Sprintf("%d 个", len(uuids)), nil)
	response.HandleSuccess(c, http.StatusOK, "处理完成", gin.H{"results": results})
}

// BatchDisableUsersHandler 处理批量禁用用户
func (h *Handler) BatchDisableUsersHandler(c *gin.Context) {
	uuids, ok := bindUserBatchUUIDs(c)
	if !ok {
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	results, err := h.adminService.BatchDisableUsers(callerUUID, uuids)
	if err != nil {
		middleware.LogOperation(c, "admin.user.batch_disable", fmt.Sprintf("%d 个", len(uuids)), err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("批量禁用用户失败", utils.Err(err))
		response.HandleInternalServerError(c, "批量禁用用户失败")
		return
	}

	for _, item := range results {
		if item.Status == "ok" {
			middleware.InvalidateUserDisabledCache(item.UUID)
			webdav.InvalidateUserAuthCache(item.UUID)
		}
	}
	middleware.LogOperation(c, "admin.user.batch_disable", fmt.Sprintf("%d 个", len(uuids)), nil)
	response.HandleSuccess(c, http.StatusOK, "处理完成", gin.H{"results": results})
}

// BatchConvertUsersToLocalHandler 处理批量把外部账号转为本地账号
func (h *Handler) BatchConvertUsersToLocalHandler(c *gin.Context) {
	var req struct {
		UUIDs       []string `json:"uuids" binding:"required"`
		NewPassword string   `json:"new_password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.HandleBadRequest(c, "请求参数错误：uuids 与 new_password 必填", nil)
		return
	}
	uuids, msg := normalizeUserBatchUUIDs(req.UUIDs)
	if msg != "" {
		response.HandleBadRequest(c, msg, nil)
		return
	}

	callerUUID := c.GetString(string(constants.ContextKeyUserUUID))
	results, err := h.adminService.BatchConvertUsersToLocal(callerUUID, uuids, req.NewPassword)
	if err != nil {
		middleware.LogOperation(c, "admin.user.batch_convert_local", fmt.Sprintf("%d 个", len(uuids)), err)
		var identityErr *services.UserIdentityError
		if errors.As(err, &identityErr) {
			response.HandleErrorCompat(c, identityErr.Status, identityErr.Message, nil)
			return
		}
		utils.Error("批量转为本地账号失败", utils.Err(err))
		response.HandleInternalServerError(c, "批量转为本地账号失败")
		return
	}

	middleware.LogOperation(c, "admin.user.batch_convert_local", fmt.Sprintf("%d 个", len(uuids)), nil)
	response.HandleSuccess(c, http.StatusOK, "处理完成", gin.H{"results": results})
}

// SessionsHandler 处理获取上传会话列表
func (h *Handler) SessionsHandler(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))

	result, err := h.adminService.ListSessions(page, pageSize)
	if err != nil {
		utils.Error("获取会话列表失败", utils.Err(err))
		response.HandleInternalServerError(c, "获取会话列表失败")
		return
	}

	response.HandleSuccess(c, http.StatusOK, "", result)
}

// CleanupSessionsHandler 清理指定的会话
func (h *Handler) CleanupSessionsHandler(c *gin.Context) {
	var req struct {
		SessionIDs []uint `json:"session_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.session.cleanup", fmt.Sprintf("%v", req.SessionIDs), err)
		response.HandleBadRequest(c, "请求格式错误", nil)
		return
	}

	cleanedCount, err := h.adminService.CleanupSessions(req.SessionIDs)
	if err != nil {
		middleware.LogOperation(c, "admin.session.cleanup", fmt.Sprintf("%v", req.SessionIDs), err)
		response.HandleInternalServerError(c, "清理会话失败")
		return
	}

	middleware.LogOperation(c, "admin.session.cleanup", fmt.Sprintf("cleaned %d sessions", cleanedCount), nil)
	response.HandleSuccess(c, http.StatusOK, fmt.Sprintf("成功清理 %d 个会话", cleanedCount), nil)
}

// CleanupAllZombieSessionsHandler 一键清理全部僵尸会话（由后端重新查询决定清理哪些）
func (h *Handler) CleanupAllZombieSessionsHandler(c *gin.Context) {
	cleanedCount, err := h.adminService.CleanupAllZombieSessions()
	if err != nil {
		middleware.LogOperation(c, "admin.session.cleanup_all", "all", err)
		response.HandleInternalServerError(c, "清理会话失败")
		return
	}

	middleware.LogOperation(c, "admin.session.cleanup_all", fmt.Sprintf("cleaned %d sessions", cleanedCount), nil)
	response.HandleSuccess(c, http.StatusOK, fmt.Sprintf("成功清理 %d 个会话", cleanedCount), nil)
}

// UploadCertHandler 处理上传 TLS 证书文件
func (h *Handler) UploadCertHandler(c *gin.Context) {
	file, err := c.FormFile("file")
	if err != nil {
		middleware.LogOperation(c, "admin.cert.upload", fmt.Sprintf("%s", file.Filename), fmt.Errorf("no file"))
		response.HandleBadRequest(c, "未上传文件", nil)
		return
	}

	// 验证文件扩展名
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if ext != ".pem" && ext != ".crt" {
		middleware.LogOperation(c, "admin.cert.upload", file.Filename, fmt.Errorf("invalid extension: %s", ext))
		response.HandleBadRequest(c, "仅支持 .pem 或 .crt 格式的证书文件", nil)
		return
	}

	// 保存到配置目录下的 certs 子目录
	certsDir := filepath.Join(appconfig.WorkDir, "certs")
	if err := os.MkdirAll(certsDir, 0755); err != nil {
		middleware.LogOperation(c, "admin.cert.upload", certsDir, err)
		response.HandleInternalServerError(c, "创建证书目录失败")
		return
	}

	// 使用固定文件名，便于管理
	destPath := filepath.Join(certsDir, "server.pem")

	// 如果已存在旧证书，先删除
	if _, err := os.Stat(destPath); err == nil {
		os.Remove(destPath)
	}

	// 保存文件
	if err := c.SaveUploadedFile(file, destPath); err != nil {
		middleware.LogOperation(c, "admin.cert.upload", destPath, err)
		response.HandleInternalServerError(c, "保存证书文件失败")
		return
	}

	middleware.LogOperation(c, "admin.cert.upload", destPath, nil)
	response.HandleSuccess(c, http.StatusOK, "证书上传成功", gin.H{
		"path": destPath,
	})
}

// UploadKeyHandler 处理上传 TLS 密钥文件
func (h *Handler) UploadKeyHandler(c *gin.Context) {
	file, err := c.FormFile("file")
	if err != nil {
		middleware.LogOperation(c, "admin.key.upload", fmt.Sprintf("%s", file.Filename), fmt.Errorf("no file"))
		response.HandleBadRequest(c, "未上传文件", nil)
		return
	}

	// 验证文件扩展名
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if ext != ".key" {
		middleware.LogOperation(c, "admin.key.upload", file.Filename, fmt.Errorf("invalid extension: %s", ext))
		response.HandleBadRequest(c, "仅支持 .key 格式的密钥文件", nil)
		return
	}

	// 保存到配置目录下的 certs 子目录
	certsDir := filepath.Join(appconfig.WorkDir, "certs")
	if err := os.MkdirAll(certsDir, 0755); err != nil {
		middleware.LogOperation(c, "admin.key.upload", certsDir, err)
		response.HandleInternalServerError(c, "创建证书目录失败")
		return
	}

	// 使用固定文件名，便于管理
	destPath := filepath.Join(certsDir, "server.key")

	// 如果已存在旧密钥，先删除
	if _, err := os.Stat(destPath); err == nil {
		os.Remove(destPath)
	}

	// 保存文件
	if err := c.SaveUploadedFile(file, destPath); err != nil {
		middleware.LogOperation(c, "admin.key.upload", destPath, err)
		response.HandleInternalServerError(c, "保存密钥文件失败")
		return
	}

	middleware.LogOperation(c, "admin.key.upload", destPath, nil)
	response.HandleSuccess(c, http.StatusOK, "密钥上传成功", gin.H{
		"path": destPath,
	})
}

// ClearRecordsHandler 清空指定类型的操作记录
func (h *Handler) ClearRecordsHandler(c *gin.Context) {
	var req struct {
		Action string `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.records.clear", req.Action, err)
		response.HandleBadRequest(c, "请提供要清空的记录类型 (search/upload/download/preview/delete)", nil)
		return
	}

	if !validRecordActions[req.Action] {
		middleware.LogOperation(c, "admin.records.clear", req.Action, fmt.Errorf("invalid action"))
		response.HandleBadRequest(c, "无效的记录类型，有效值: search, upload, download, preview, delete", nil)
		return
	}

	repo := repositories.NewRecordRepository(h.db)
	// 删除前先收集受影响的计数重算目标：记录删除后无法再反查其归属的文件。
	// 收集失败则中止，避免"记录已删、次数未回退"的不一致状态。
	paths, tempIDs, err := repo.CollectRecountTargets(req.Action, 0)
	if err != nil {
		middleware.LogOperation(c, "admin.records.clear", req.Action, err)
		utils.Error("收集下载计数重算目标失败", utils.String("action", req.Action), utils.Err(err))
		response.HandleInternalServerError(c, "清空记录失败")
		return
	}

	count, err := repo.DeleteByAction(req.Action)
	if err != nil {
		middleware.LogOperation(c, "admin.records.clear", req.Action, err)
		utils.Error("清空操作记录失败", utils.String("action", req.Action), utils.Err(err))
		response.HandleInternalServerError(c, "清空记录失败")
		return
	}

	// 记录是下载次数的唯一真源：删除后按剩余记录幂等重算，使索引表计数同步回退
	services.RecountPublicDownloadCounts(h.db, paths)
	services.RecountTempDownloadCounts(h.db, tempIDs)
	h.invalidateAnalyticsCache()

	middleware.LogOperation(c, "admin.records.clear", req.Action, nil)
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"action": req.Action,
		"count":  count,
	})
}

// DeleteRecordHandler 删除单条操作记录（管理员）
func (h *Handler) DeleteRecordHandler(c *gin.Context) {
	var req struct {
		ID     uint   `json:"id" binding:"required"`
		Action string `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.LogOperation(c, "admin.records.delete", fmt.Sprintf("%d/%s", req.ID, req.Action), err)
		response.HandleBadRequest(c, "请提供记录ID和记录类型 (search/upload/download/preview/delete)", nil)
		return
	}

	if !validRecordActions[req.Action] {
		middleware.LogOperation(c, "admin.records.delete", fmt.Sprintf("%d/%s", req.ID, req.Action), fmt.Errorf("invalid action"))
		response.HandleBadRequest(c, "无效的记录类型，有效值: search, upload, download, preview, delete", nil)
		return
	}

	repo := repositories.NewRecordRepository(h.db)
	// 删除前先收集受影响的计数重算目标（记录删除后无法再反查其归属的文件）
	paths, tempIDs, err := repo.CollectRecountTargets(req.Action, req.ID)
	if err != nil {
		middleware.LogOperation(c, "admin.records.delete", fmt.Sprintf("%d/%s", req.ID, req.Action), err)
		utils.Error("收集下载计数重算目标失败", utils.Int64("id", int64(req.ID)), utils.String("action", req.Action), utils.Err(err))
		response.HandleInternalServerError(c, "删除记录失败")
		return
	}

	count, err := repo.DeleteByIDAndAction(req.ID, req.Action)
	if err != nil {
		middleware.LogOperation(c, "admin.records.delete", fmt.Sprintf("%d/%s", req.ID, req.Action), err)
		utils.Error("删除操作记录失败", utils.Int64("id", int64(req.ID)), utils.String("action", req.Action), utils.Err(err))
		response.HandleInternalServerError(c, "删除记录失败")
		return
	}
	if count == 0 {
		middleware.LogOperation(c, "admin.records.delete", fmt.Sprintf("%d/%s", req.ID, req.Action), fmt.Errorf("record not found"))
		response.HandleBadRequest(c, "记录不存在或类型不匹配", nil)
		return
	}

	// 记录是下载次数的唯一真源：删除后按剩余记录幂等重算，使索引表计数同步回退
	services.RecountPublicDownloadCounts(h.db, paths)
	services.RecountTempDownloadCounts(h.db, tempIDs)
	h.invalidateAnalyticsCache()

	middleware.LogOperation(c, "admin.records.delete", fmt.Sprintf("%d/%s", req.ID, req.Action), nil)
	response.HandleSuccess(c, http.StatusOK, "删除成功", gin.H{
		"id":     req.ID,
		"action": req.Action,
	})
}
