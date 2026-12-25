package temp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestReadTempUploadID 回归测试：finalize 的 upload_id 约定为 JSON 数字。
// 历史 bug 把该字段绑定到 string，数字反序列化失败后被静默忽略并误报「缺少上传ID」。
func TestReadTempUploadID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name    string
		body    string
		want    string
		wantErr bool
	}{
		{name: "数字", body: `{"upload_id":321}`, want: "321"},
		{name: "缺少字段", body: `{}`, wantErr: true},
		{name: "空值", body: `{"upload_id":null}`, wantErr: true},
		{name: "字符串不被接受", body: `{"upload_id":"321"}`, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/api/v1/web/temp/uploads/finalize", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")

			got, err := readTempUploadID(c)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("readTempUploadID() = %q, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("readTempUploadID() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("readTempUploadID() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHandleTempSessionErr 回归测试：会话校验错误必须按类别映射状态码，
// 参数错误不能被报成 404「缺少上传ID」。
func TestHandleTempSessionErr(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "参数错误", err: errInvalidTempUploadID, want: http.StatusBadRequest},
		{name: "会话不存在", err: errTempSessionNotFound, want: http.StatusNotFound},
		{name: "IP不匹配", err: os.ErrPermission, want: http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/api/v1/web/temp/uploads/sessions/1", nil)

			handleTempSessionErr(c, tc.err)
			if w.Code != tc.want {
				t.Fatalf("handleTempSessionErr() status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}
