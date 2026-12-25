package file

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestGetAndVerifySessionInvalidID 回归测试：
// 参数问题（缺少/非数字/字符串 upload_id）必须归为 errInvalidSessionID（400），
// 不能被误判成会话不存在（404）。
func TestGetAndVerifySessionInvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name string
		body string
	}{
		{name: "缺少字段", body: `{}`},
		{name: "空值", body: `{"upload_id":null}`},
		{name: "字符串", body: `{"upload_id":"321"}`},
	}

	// 只走参数解析分支：非法 ID 在访问数据库前即返回，无需初始化仓储
	h := &PrivateUploadHandler{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/api/v1/web/private/uploads/finalize", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")

			if _, err := h.getAndVerifySession(c, "user-1"); !errors.Is(err, errInvalidSessionID) {
				t.Fatalf("getAndVerifySession() error = %v, want errInvalidSessionID", err)
			}
		})
	}
}
