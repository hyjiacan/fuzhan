package message

import (
	"net/http"
	"strconv"

	"fuzhan/internal/constants"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"fuzhan/pkg/response"

	"github.com/gin-gonic/gin"
)

// Handler 消息中心 HTTP 处理器。
type Handler struct {
	svc *Service
}

// NewHandler 创建消息中心处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// resolveScope 依据登录态与 audience 参数解析消息可见范围。
// audience=admin 仅管理员可用；未指定时管理员默认看系统消息、登录用户看自己的消息；
// 匿名访客无任何可见范围（返回 false）。
func resolveScope(c *gin.Context) (Scope, bool) {
	role, _ := c.Get(string(constants.ContextKeyRole))
	roleStr, _ := role.(string)

	uidVal, _ := c.Get(string(constants.ContextKeyUserUUID))
	uid, _ := uidVal.(string)

	switch c.Query("audience") {
	case models.MessageAudienceAdmin:
		if roleStr != "admin" {
			return Scope{}, false
		}
		return AdminScope(), true
	case models.MessageAudienceUser:
		if uid == "" {
			return Scope{}, false
		}
		return UserScope(uid), true
	}

	if roleStr == "admin" {
		return AdminScope(), true
	}
	if uid != "" {
		return UserScope(uid), true
	}
	return Scope{}, false
}

// List GET /api/v1/web/messages
func (h *Handler) List(c *gin.Context) {
	scope, ok := resolveScope(c)
	if !ok {
		response.HandleUnauthorized(c, "请先登录后查看消息")
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	q := Query{
		Page:       page,
		PageSize:   pageSize,
		Category:   c.Query("category"),
		UnreadOnly: c.Query("unread_only") == "true",
	}
	if q.Page < 1 {
		q.Page = 1
	}

	items, total, summary, err := h.svc.List(scope, q)
	if err != nil {
		utils.Error("查询系统消息失败", utils.Err(err))
		response.HandleInternalServerError(c, "查询系统消息失败")
		return
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"list":        items,
		"total":       total,
		"unread":      summary.Unread,
		"by_category": summary.ByCategory,
		"page":        q.Page,
		"page_size":   q.PageSize,
	})
}

// UnreadCount GET /api/v1/web/messages/unread-count
func (h *Handler) UnreadCount(c *gin.Context) {
	scope, ok := resolveScope(c)
	if !ok {
		response.HandleSuccess(c, http.StatusOK, "", gin.H{"unread": 0, "by_category": map[string]int64{}})
		return
	}
	summary, err := h.svc.UnreadCount(scope)
	if err != nil {
		utils.Error("查询未读消息数量失败", utils.Err(err))
		response.HandleInternalServerError(c, "查询未读消息数量失败")
		return
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"unread":      summary.Unread,
		"by_category": summary.ByCategory,
	})
}

// MarkRead POST /api/v1/web/messages/read
// 支持批量标记：ids 为空且 all=true 时按范围（可再按 category 收窄）标记全部未读。
func (h *Handler) MarkRead(c *gin.Context) {
	scope, ok := resolveScope(c)
	if !ok {
		response.HandleUnauthorized(c, "请先登录后操作消息")
		return
	}
	var req struct {
		IDs      []uint `json:"ids"`
		All      bool   `json:"all"`
		Category string `json:"category"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.HandleBadRequest(c, "请求数据格式错误", nil)
		return
	}
	if !req.All && len(req.IDs) == 0 {
		response.HandleBadRequest(c, "ids 不能为空", nil)
		return
	}
	if err := h.svc.MarkRead(scope, req.IDs, req.All, req.Category); err != nil {
		utils.Error("标记消息已读失败", utils.Err(err))
		response.HandleInternalServerError(c, "标记已读失败")
		return
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{"ok": true})
}

// MergeAnonymous POST /api/v1/web/messages/merge
// 将匿名期间的个人消息归属到当前登录用户（未登录或未携带匿名标识时静默成功）。
func (h *Handler) MergeAnonymous(c *gin.Context) {
	anonymousID := c.GetHeader("X-Anonymous-ID")
	if anonymousID == "" {
		response.HandleSuccess(c, http.StatusOK, "", nil)
		return
	}
	uidVal, exists := c.Get(string(constants.ContextKeyUserUUID))
	uid, _ := uidVal.(string)
	if !exists || uid == "" {
		response.HandleSuccess(c, http.StatusOK, "", nil)
		return
	}
	if err := h.svc.MergeAnonymous(anonymousID, uid); err != nil {
		utils.Error("合并匿名消息失败", utils.Err(err))
		response.HandleInternalServerError(c, "合并消息失败")
		return
	}
	response.HandleSuccess(c, http.StatusOK, "", nil)
}
