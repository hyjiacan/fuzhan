package openapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"

	"fuzhan/internal/constants"
	"fuzhan/internal/models"

	"github.com/gin-gonic/gin"
)

// CallerIdentity 描述一次进程内调用（如 MCP 工具）的调用者身份。
// 它与 AuthGateMiddleware 写入 gin.Context 的身份字段一一对应，
// 使进程内执行 handler 时能还原完全一致的 scope 与路径授权语义。
type CallerIdentity struct {
	UserID       uint
	Scopes       string // 逗号分隔的 scope 列表
	AllowedPaths string // 换行分隔的允许路径；空表示不限
	Username     string
	Role         string
	UserUUID     string
}

// HasScope 判断调用者是否具备指定 scope（复用 models.ScopeContains 的层级语义）。
func (id CallerIdentity) HasScope(required string) bool {
	return models.ScopeContains(id.Scopes, required)
}

// HasAnyScope 判断调用者是否具备 required 中任一 scope。
func (id CallerIdentity) HasAnyScope(required ...string) bool {
	for _, scope := range required {
		if id.HasScope(scope) {
			return true
		}
	}
	return false
}

// CallerFromGin 从已完成鉴权的 gin 上下文提取调用者身份。
func CallerFromGin(c *gin.Context) CallerIdentity {
	id := CallerIdentity{}
	if v, ok := c.Get(scopesContextKey); ok {
		switch scopes := v.(type) {
		case []string:
			id.Scopes = strings.Join(scopes, ",")
		case string:
			id.Scopes = scopes
		}
	}
	if v, ok := c.Get(allowedPathsContextKey); ok {
		if s, ok := v.(string); ok {
			id.AllowedPaths = s
		}
	}
	if v, ok := c.Get(userIDContextKey); ok {
		if n, ok := v.(uint); ok {
			id.UserID = n
		}
	}
	if v, ok := c.Get(string(constants.ContextKeyUsername)); ok {
		id.Username, _ = v.(string)
	}
	if v, ok := c.Get(string(constants.ContextKeyRole)); ok {
		id.Role, _ = v.(string)
	}
	if v, ok := c.Get(string(constants.ContextKeyUserUUID)); ok {
		id.UserUUID, _ = v.(string)
	}
	return id
}

// applyTo 把调用者身份写入内部构造的 gin 上下文，供 handler 读取 scope / 路径授权。
func (id CallerIdentity) applyTo(c *gin.Context) {
	c.Set(scopesContextKey, splitScopes(id.Scopes))
	c.Set(allowedPathsContextKey, id.AllowedPaths)
	c.Set(userIDContextKey, id.UserID)
	if id.Username != "" {
		c.Set(string(constants.ContextKeyUsername), id.Username)
	}
	if id.Role != "" {
		c.Set(string(constants.ContextKeyRole), id.Role)
	}
	if id.UserUUID != "" {
		c.Set(string(constants.ContextKeyUserUUID), id.UserUUID)
	}
}

// callerContextKey 调用者身份在 context.Context 中的键。
type callerContextKey struct{}

// ContextWithCaller 把调用者身份写入请求上下文。
func ContextWithCaller(ctx context.Context, id CallerIdentity) context.Context {
	return context.WithValue(ctx, callerContextKey{}, id)
}

// CallerFromContext 读取请求上下文中的调用者身份。
func CallerFromContext(ctx context.Context) (CallerIdentity, bool) {
	id, ok := ctx.Value(callerContextKey{}).(CallerIdentity)
	return id, ok
}

// InvokeResult 进程内执行 handler 的结果（HTTP 状态码 + 原始响应体）。
type InvokeResult struct {
	Status int
	Body   []byte
}

// InvokeHandler 以 ContextWithCaller 注入的调用者身份进程内执行 Open API handler。
// 复用现有 handler 的参数解析、scope 校验与响应信封，不产生额外 HTTP 往返。
func InvokeHandler(ctx context.Context, method, target string, body []byte, contentType string,
	params gin.Params, fn gin.HandlerFunc) (InvokeResult, error) {
	id, ok := CallerFromContext(ctx)
	if !ok {
		return InvokeResult{}, errors.New("缺少调用者身份")
	}

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(method, target, reader)
	req = req.WithContext(ctx)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	c.Request = req
	c.Params = params
	id.applyTo(c)

	fn(c)
	return InvokeResult{Status: recorder.Code, Body: recorder.Body.Bytes()}, nil
}
