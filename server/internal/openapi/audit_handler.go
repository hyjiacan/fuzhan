package openapi

import (
	"net/http"
	"strconv"
	"time"

	"fuzhan/internal/repositories"
	"fuzhan/internal/utils"
	"fuzhan/pkg/response"

	"github.com/gin-gonic/gin"
)

// ApiKeyCallHandler API Key 调用审计查询处理器（管理端）
type ApiKeyCallHandler struct {
	repo repositories.ApiKeyCallStore
}

// NewApiKeyCallHandler 创建审计查询处理器
func NewApiKeyCallHandler(repo repositories.ApiKeyCallStore) *ApiKeyCallHandler {
	return &ApiKeyCallHandler{repo: repo}
}

// ListCalls 分页查询 API Key 调用审计
func (h *ApiKeyCallHandler) ListCalls(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))

	f := repositories.ApiKeyCallFilter{
		KeyID:    c.Query("key_id"),
		Result:   c.Query("result"),
		ClientIP: c.Query("client_ip"),
		Method:   c.Query("method"),
		Q:        c.Query("query"),
	}
	if uid, err := strconv.ParseUint(c.Query("user_id"), 10, 64); err == nil {
		f.UserID = uint(uid)
	}
	if from := c.Query("from"); from != "" {
		t, err := parseTime(from)
		if err != nil {
			response.HandleBadRequest(c, "开始时间格式错误", nil)
			return
		}
		f.From = t
	}
	if to := c.Query("to"); to != "" {
		t, err := parseTime(to)
		if err != nil {
			response.HandleBadRequest(c, "结束时间格式错误", nil)
			return
		}
		f.To = t
	}

	list, total, err := h.repo.List(f, page, pageSize)
	if err != nil {
		utils.Error("查询 API Key 调用审计失败", utils.Err(err))
		response.HandleInternalServerError(c, "查询 API Key 调用审计失败")
		return
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"list": list,
		"pagination": gin.H{
			"page":      page,
			"page_size": pageSize,
			"total":     total,
		},
	})
}

var auditTimeLayouts = []string{
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// parseTime 解析查询时间：支持 Unix 毫秒整数（规范约定）与常见日期字符串，统一按 UTC 处理
func parseTime(s string) (time.Time, error) {
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil && ms > 0 {
		return time.UnixMilli(ms).UTC(), nil
	}
	for _, layout := range auditTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, &time.ParseError{Layout: time.RFC3339, Value: s}
}
