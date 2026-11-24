package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"

	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
)

// activityBodyLimit 单次 API 活动日志捕获的请求体/响应体上限（64KB）。
// 超过上限只记录 _truncated 标记，不再解析/脱敏，避免开销与内存随 body 大小线性增长。
const activityBodyLimit = 64 << 10

// apiActivity 记录一次 API 请求的“做了什么 / 请求数据 / 异常”。
// 请求体仅捕获 JSON；响应体仅捕获 JSON，且各自最多缓存 activityBodyLimit 字节，
// 超限只记录截断标记，避免大 body 被整体驻留内存与反复解析。
// 响应到前端的具体数据（data）不记录，仅从响应中提取异常消息。
type apiActivity struct {
	request string // 请求数据（query + JSON body，已脱敏）
	errMsg  string // 异常消息（失败时的响应 message）
}

// bodyCaptureWriter 透传响应写入，同时旁路缓存 JSON 响应体用于日志。
// 仅覆盖 Write/WriteString，其余方法由内嵌的 gin.ResponseWriter 提供。
type bodyCaptureWriter struct {
	gin.ResponseWriter
	buf       bytes.Buffer
	truncated bool // 响应体超过 activityBodyLimit，后续不再缓存
}

func (w *bodyCaptureWriter) Write(b []byte) (int, error) {
	w.capture(b)
	return w.ResponseWriter.Write(b)
}

func (w *bodyCaptureWriter) WriteString(s string) (int, error) {
	w.capture([]byte(s))
	return w.ResponseWriter.WriteString(s)
}

// capture 仅缓存 JSON 响应体，且最多缓存 activityBodyLimit 字节；
// 非 JSON（文件下载、SSE 流等）不缓存，超限后置 truncated 并停止 append。
func (w *bodyCaptureWriter) capture(b []byte) {
	if !isJSONContentType(w.Header().Get("Content-Type")) {
		return
	}
	if w.truncated {
		return
	}
	remain := activityBodyLimit - w.buf.Len()
	if remain <= 0 {
		w.truncated = true
		return
	}
	if len(b) > remain {
		w.buf.Write(b[:remain])
		w.truncated = true
		return
	}
	w.buf.Write(b)
}

func isJSONContentType(ct string) bool {
	return strings.Contains(strings.ToLower(ct), "application/json")
}

// startAPIActivity 在 c.Next() 前调用：捕获请求数据并包装响应写入器。
func startAPIActivity(c *gin.Context) (*apiActivity, *bodyCaptureWriter) {
	act := &apiActivity{request: captureRequestData(c)}
	w := &bodyCaptureWriter{ResponseWriter: c.Writer}
	c.Writer = w
	return act, w
}

// finish 在 c.Next() 后调用：解析响应体，提取异常消息。
func (a *apiActivity) finish(w *bodyCaptureWriter) {
	// 响应体已超限：只缓存了前缀，JSON 可能不完整，直接跳过解析
	if w.truncated {
		return
	}
	// 仅解析 JSON 响应；文件下载等二进制响应只保留状态码，不做解析
	if !isJSONContentType(w.Header().Get("Content-Type")) {
		return
	}
	raw := bytes.TrimSpace(w.buf.Bytes())
	if len(raw) == 0 {
		return
	}
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return
	}
	if !resp.Success {
		a.errMsg = resp.Message
	}
}

// captureRequestData 汇总请求数据：查询串 + JSON 请求体（均已脱敏）。
func captureRequestData(c *gin.Context) string {
	parts := make([]string, 0, 2)
	if q := utils.SanitizeQuery(c.Request.URL.RawQuery); q != "" {
		parts = append(parts, "?"+q)
	}
	if b := captureJSONBody(c); b != "" {
		parts = append(parts, b)
	}
	return strings.Join(parts, " ")
}

// captureJSONBody 读取并还原 JSON 请求体，保证后续绑定仍能读到全部内容。
// 单次最多解析 activityBodyLimit 字节：已知 Content-Length 超限时不读取 body；
// 实际读取超限时只还原（MultiReader 拼接）并由日志记录截断标记，不再解析/脱敏。
// 非 JSON 请求体（如分片上传的 multipart）不读取，避免无谓的内存占用。
func captureJSONBody(c *gin.Context) string {
	if c.Request.Body == nil {
		return ""
	}
	if !isJSONContentType(c.Request.Header.Get("Content-Type")) {
		return ""
	}
	// 已知超限：不读取 body，原样交给后续 handler，仅记录截断标记
	if c.Request.ContentLength > activityBodyLimit {
		return truncatedBodyMarker(c.Request.ContentLength)
	}
	orig := c.Request.Body
	buf, err := io.ReadAll(io.LimitReader(orig, activityBodyLimit+1))
	if err != nil {
		// 还原已读内容，保证后续绑定仍能读到数据
		c.Request.Body = io.NopCloser(bytes.NewReader(buf))
		return ""
	}
	if len(buf) > activityBodyLimit {
		// 超限：日志只记录截断标记，不再解析/脱敏；
		// 已读的字节（含用于判定超限的 1 字节探测位）与剩余部分通过 MultiReader
		// 拼接后还原，保证后续绑定仍能拿到完整 body。
		c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(buf), orig))
		return truncatedBodyMarker(c.Request.ContentLength)
	}
	// 未超限：还原完整请求体，走正常脱敏流程
	c.Request.Body = io.NopCloser(bytes.NewReader(buf))
	return sanitizeJSON(buf)
}

// truncatedBodyMarker 生成请求体截断标记（合法 JSON），size 未知时填 -1。
func truncatedBodyMarker(size int64) string {
	if size <= 0 {
		size = -1
	}
	return `{"_truncated":true,"size":` + strconv.FormatInt(size, 10) + `}`
}

// sanitizeJSON 解析 JSON 后脱敏并重新序列化。
// 调用方（captureJSONBody）已把输入限制在 activityBodyLimit 内，这里的解析开销有上界。
// 解析/序列化失败时按文本兜底脱敏，绝不原样输出，避免密钥落盘。
func sanitizeJSON(raw []byte) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var v interface{}
	if err := json.Unmarshal(raw, &v); err == nil {
		redactSensitive(v)
		if out, merr := json.Marshal(v); merr == nil {
			return string(out)
		}
	}
	return scrubJSONText(string(raw))
}

// redactSensitive 递归替换敏感字段的值。
func redactSensitive(v interface{}) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, val := range t {
			if utils.IsSensitiveKey(k) {
				t[k] = "***"
				continue
			}
			redactSensitive(val)
		}
	case []interface{}:
		for _, item := range t {
			redactSensitive(item)
		}
	}
}

// jsonStringFieldRe 匹配 JSON 中的 "key": "value" 字符串字段。
var jsonStringFieldRe = regexp.MustCompile(`"([^"\\]*(?:\\.[^"\\]*)*)"\s*:\s*"((?:[^"\\]|\\.)*)"`)

// scrubJSONText 在 JSON 无法解析时，按字段名对 "key":"value" 做兜底脱敏。
func scrubJSONText(s string) string {
	return jsonStringFieldRe.ReplaceAllStringFunc(s, func(m string) string {
		colon := strings.Index(m, ":")
		if colon < 0 {
			return m
		}
		key := strings.Trim(strings.TrimSpace(m[:colon]), `"`)
		if !utils.IsSensitiveKey(key) {
			return m
		}
		return `"` + key + `": "***"`
	})
}
