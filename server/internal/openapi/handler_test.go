package openapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/services"
	"fuzhan/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupOpenAPIHandlerDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.FileRecordPublic{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	return db
}

func newTestContext(method, target string, scopes []string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, nil)
	if scopes != nil {
		c.Set(scopesContextKey, scopes)
	}
	return c, w
}

func TestListFilesRejectsInvalidParams(t *testing.T) {
	db := setupOpenAPIHandlerDB(t)
	h := NewHandler(db, nil, nil, map[string]string{}, nil, nil, nil, nil, 0)

	invalid := []string{
		"/?page=0",
		"/?page=abc",
		"/?page_size=0",
		"/?page_size=101",
		"/?sort=foo",
		"/?order=bad",
	}
	for _, target := range invalid {
		c, w := newTestContext(http.MethodGet, target, nil)
		h.ListFiles(c)
		if w.Code != http.StatusBadRequest {
			t.Errorf("目标 %s: 期望 400，实际 %d，响应 %s", target, w.Code, w.Body.String())
		}
	}

	// 路径来自 URL 路径段，非法值应被拒绝
	for _, raw := range []string{"/docs/../other"} {
		c, w := newTestContext(http.MethodGet, "/", nil)
		c.Params = gin.Params{{Key: "path", Value: raw}}
		h.ListFiles(c)
		if w.Code != http.StatusBadRequest {
			t.Errorf("路径 %s: 期望 400，实际 %d，响应 %s", raw, w.Code, w.Body.String())
		}
	}

	valid := []string{"/", "/?page=1&page_size=10&sort=size&order=desc"}
	for _, target := range valid {
		c, w := newTestContext(http.MethodGet, target, nil)
		h.ListFiles(c)
		if w.Code != http.StatusOK {
			t.Errorf("目标 %s: 期望 200，实际 %d，响应 %s", target, w.Code, w.Body.String())
		}
	}

	// 合法路径段
	c, w := newTestContext(http.MethodGet, "/", nil)
	c.Params = gin.Params{{Key: "path", Value: "/docs"}}
	h.ListFiles(c)
	if w.Code != http.StatusOK {
		t.Errorf("路径 /docs: 期望 200，实际 %d，响应 %s", w.Code, w.Body.String())
	}
}

func TestListFilesDefaultsWhenParamsAbsent(t *testing.T) {
	db := setupOpenAPIHandlerDB(t)
	h := NewHandler(db, nil, nil, map[string]string{}, nil, nil, nil, nil, 0)

	c, w := newTestContext(http.MethodGet, "/", nil)
	h.ListFiles(c)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", w.Code)
	}

	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Path       string `json:"path"`
			Pagination struct {
				Page     int64 `json:"page"`
				PageSize int64 `json:"page_size"`
			} `json:"pagination"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if !body.Success || body.Data.Path != "/" || body.Data.Pagination.Page != 1 || body.Data.Pagination.PageSize != 50 {
		t.Fatalf("默认值不符合预期: %s", w.Body.String())
	}
}

func TestOptionalIntQueryRejectsIllegalValues(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		def  int64
		min  int64
		max  int64
	}{
		{"min_size", "-1", 0, 0, 0},
		{"page", "0", 1, 1, 0},
		{"page_size", "101", 50, 1, 100},
		{"page_size", "abc", 50, 1, 100},
	}
	for _, tc := range cases {
		c, w := newTestContext(http.MethodGet, "/?"+tc.name+"="+tc.raw, nil)
		if _, ok := optionalIntQuery(c, tc.name, tc.def, tc.min, tc.max); ok {
			t.Errorf("%s=%s: 期望拒绝，实际接受", tc.name, tc.raw)
		}
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s=%s: 期望 400，实际 %d", tc.name, tc.raw, w.Code)
		}
	}

	c, _ := newTestContext(http.MethodGet, "/", nil)
	if v, ok := optionalIntQuery(c, "min_size", 0, 0, 0); !ok || v != 0 {
		t.Fatalf("缺省 min_size 应返回默认值 0，实际 %d，ok=%v", v, ok)
	}
}

func TestParseSearchExtensionsRejectsIllegalValues(t *testing.T) {
	invalid := []string{"pdf,,docx", "a*", "abcdefghijklmnopqrstuvwxyz", "1,2,3,4,5,6,7,8,9,10,11"}
	for _, raw := range invalid {
		if _, err := parseSearchExtensions(raw); err == nil {
			t.Errorf("ext=%q: 期望返回错误，实际接受", raw)
		}
	}

	got, err := parseSearchExtensions(".PDF, docx")
	if err != nil {
		t.Fatalf("合法扩展名解析失败: %v", err)
	}
	if len(got) != 2 || got[0] != "pdf" || got[1] != "docx" {
		t.Fatalf("扩展名解析不符合预期: %#v", got)
	}
}

func TestListFilesAppliesAllowedPaths(t *testing.T) {
	db := setupOpenAPIHandlerDB(t)
	h := NewHandler(db, nil, nil, map[string]string{"docs": "", "other": ""}, nil, nil, nil, nil, 0)

	records := []models.FileRecordPublic{
		{FileRecordBase: models.FileRecordBase{FileName: "sub", FilePath: "/sub", FullPath: "/docs/sub", RootName: "docs", IsDir: true, Status: models.FileStatusActive}},
		{FileRecordBase: models.FileRecordBase{FileName: "a.txt", FilePath: "/sub/a.txt", FullPath: "/docs/sub/a.txt", RootName: "docs", FileSize: 10, Status: models.FileStatusActive}},
		{FileRecordBase: models.FileRecordBase{FileName: "b.txt", FilePath: "/b.txt", FullPath: "/docs/b.txt", RootName: "docs", FileSize: 20, Status: models.FileStatusActive}},
		{FileRecordBase: models.FileRecordBase{FileName: "c.txt", FilePath: "/c.txt", FullPath: "/other/c.txt", RootName: "other", FileSize: 30, Status: models.FileStatusActive}},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}

	pathsOf := func(t *testing.T, pathParam string, allowed string) (int, []string) {
		t.Helper()
		c, w := newTestContext(http.MethodGet, "/", nil)
		c.Params = gin.Params{{Key: "path", Value: pathParam}}
		c.Set(allowedPathsContextKey, allowed)
		h.ListFiles(c)
		if w.Code != http.StatusOK {
			return w.Code, nil
		}
		var body struct {
			Data struct {
				Files []struct {
					Path string `json:"path"`
				} `json:"files"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		paths := make([]string, 0, len(body.Data.Files))
		for _, f := range body.Data.Files {
			paths = append(paths, f.Path)
		}
		return w.Code, paths
	}

	code, paths := pathsOf(t, "/", "/docs/sub")
	if code != http.StatusOK || len(paths) != 2 {
		t.Fatalf("根目录列表应裁剪到允许路径: code=%d paths=%v", code, paths)
	}

	code, paths = pathsOf(t, "/docs", "/docs/sub")
	if code != http.StatusOK || len(paths) != 2 {
		t.Fatalf("上级目录列表应只返回允许范围: code=%d paths=%v", code, paths)
	}

	if code, _ = pathsOf(t, "/other", "/docs/sub"); code != http.StatusForbidden {
		t.Fatalf("允许范围外目录应返回 403，实际 %d", code)
	}

	code, paths = pathsOf(t, "/docs", "")
	if code != http.StatusOK || len(paths) != 3 {
		t.Fatalf("未配置允许路径时应返回全部记录: code=%d paths=%v", code, paths)
	}
}

func TestGetFileInfoHidesOutOfScopeExistence(t *testing.T) {
	db := setupOpenAPIHandlerDB(t)
	h := NewHandler(db, nil, nil, map[string]string{"docs": "", "other": ""}, nil, nil, nil, nil, 0)

	records := []models.FileRecordPublic{
		{FileRecordBase: models.FileRecordBase{FileName: "a.txt", FilePath: "/a.txt", FullPath: "/docs/a.txt", RootName: "docs", FileSize: 10, Status: models.FileStatusActive}},
		{FileRecordBase: models.FileRecordBase{FileName: "c.txt", FilePath: "/c.txt", FullPath: "/other/c.txt", RootName: "other", FileSize: 30, Status: models.FileStatusActive}},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}

	// 范围外路径：无论是否存在都返回 403，不产生存在性差异。
	c, w := newTestContext(http.MethodGet, "/", nil)
	c.Params = gin.Params{{Key: "path", Value: "/other/c.txt"}}
	c.Set(allowedPathsContextKey, "/docs")
	h.GetFileInfo(c)
	if w.Code != http.StatusForbidden {
		t.Fatalf("范围外路径应返回 403，实际 %d", w.Code)
	}

	// 范围内路径正常返回。
	c, w = newTestContext(http.MethodGet, "/", nil)
	c.Params = gin.Params{{Key: "path", Value: "/docs/a.txt"}}
	c.Set(allowedPathsContextKey, "/docs")
	h.GetFileInfo(c)
	if w.Code != http.StatusOK {
		t.Fatalf("范围内路径应返回 200，实际 %d", w.Code)
	}
}

// TestExportFilesStreamsValidJSON 验证 files/export 的逐条流式输出仍是完整合法的统一响应：
// success/code/message/data 结构不变，files 为 JSON 数组，且 total/returned/truncated 语义正确。
func TestExportFilesStreamsValidJSON(t *testing.T) {
	db := setupOpenAPIHandlerDB(t)
	h := NewHandler(db, nil, nil, map[string]string{"docs": ""}, nil, nil, nil, nil, 0)

	records := []models.FileRecordPublic{
		{FileRecordBase: models.FileRecordBase{FileName: "a.txt", FilePath: "/a.txt", FullPath: "/docs/a.txt", RootName: "docs", FileSize: 10, Status: models.FileStatusActive}},
		{FileRecordBase: models.FileRecordBase{FileName: "b.txt", FilePath: "/b.txt", FullPath: "/docs/b.txt", RootName: "docs", FileSize: 20, Status: models.FileStatusActive}},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}

	c, w := newTestContext(http.MethodGet, "/api/v1/open/files/export?limit=1", nil)
	h.ExportFiles(c)

	var resp struct {
		Success bool `json:"success"`
		Code    int  `json:"code"`
		Data    struct {
			Path      string                   `json:"path"`
			Files     []map[string]interface{} `json:"files"`
			Total     int64                    `json:"total"`
			Returned  int                      `json:"returned"`
			Truncated bool                     `json:"truncated"`
			Limit     int64                    `json:"limit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("流式响应不是合法 JSON: %v, body=%s", err, w.Body.String())
	}
	if !resp.Success || resp.Code != 0 {
		t.Errorf("期望 success=true/code=0，实际 %+v", resp)
	}
	if resp.Data.Total != 2 || resp.Data.Returned != 1 || !resp.Data.Truncated || resp.Data.Limit != 1 {
		t.Errorf("流式导出统计不符合期望: %+v", resp.Data)
	}
	if len(resp.Data.Files) != 1 || resp.Data.Files[0]["name"] != "a.txt" {
		t.Errorf("期望仅返回首条 a.txt，实际 %+v", resp.Data.Files)
	}
}

// TestStatsFilesCachesResult 验证 files/stats 的 60s 进程内缓存：窗口内新增记录不会触发重算。
func TestStatsFilesCachesResult(t *testing.T) {
	db := setupOpenAPIHandlerDB(t)
	h := NewHandler(db, nil, nil, map[string]string{"docs": ""}, nil, nil, nil, nil, 0)

	first := models.FileRecordPublic{FileRecordBase: models.FileRecordBase{
		FileName: "a.txt", FilePath: "/a.txt", FullPath: "/docs/a.txt", RootName: "docs",
		FileSize: 10, Status: models.FileStatusActive,
	}}
	if err := db.Create(&first).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}

	c, w := newTestContext(http.MethodGet, "/api/v1/open/files/stats", nil)
	h.StatsFiles(c)
	var resp1 struct {
		Data struct {
			TotalCount int64 `json:"total_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("解析首次统计响应失败: %v", err)
	}
	if resp1.Data.TotalCount != 1 {
		t.Fatalf("首次统计 total_count 期望 1，实际 %d", resp1.Data.TotalCount)
	}

	second := first
	second.ID = 0
	second.FileName = "b.txt"
	second.FilePath = "/b.txt"
	second.FullPath = "/docs/b.txt"
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("写入第二条记录失败: %v", err)
	}

	c, w = newTestContext(http.MethodGet, "/api/v1/open/files/stats", nil)
	h.StatsFiles(c)
	var resp2 struct {
		Data struct {
			TotalCount int64 `json:"total_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("解析二次统计响应失败: %v", err)
	}
	if resp2.Data.TotalCount != 1 {
		t.Errorf("缓存窗口内 total_count 期望仍为 1，实际 %d", resp2.Data.TotalCount)
	}
}

func TestDeleteFilePermissionSplit(t *testing.T) {
	root := t.TempDir()
	// FileService.resolvePath 依赖全局根目录映射，测试中临时注册并在结束后恢复。
	origin := appconfig.RootNames
	appconfig.RootNames = map[string]string{"docs": root}
	t.Cleanup(func() { appconfig.RootNames = origin })

	storages := map[string]storage.Storage{"docs": storage.NewLocalStorage(root)}
	h := NewHandler(nil, nil, nil, map[string]string{"docs": root}, storages,
		nil, services.NewFileService(storages), nil, 0)

	prepare := func(t *testing.T) {
		t.Helper()
		_ = os.RemoveAll(filepath.Join(root, "dir"))
		_ = os.Remove(filepath.Join(root, "file.txt"))
		if err := os.MkdirAll(filepath.Join(root, "dir", "sub"), 0o755); err != nil {
			t.Fatalf("创建目录失败: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("hello"), 0o644); err != nil {
			t.Fatalf("创建文件失败: %v", err)
		}
	}

	cases := []struct {
		name          string
		scopes        []string
		path          string
		status        int
		expectDeleted string
		mustExist     string
	}{
		{"文件权限删文件", []string{models.ScopeFilesDelete}, "/docs/file.txt", http.StatusOK, filepath.Join(root, "file.txt"), ""},
		{"文件权限删目录", []string{models.ScopeFilesDelete}, "/docs/dir", http.StatusForbidden, "", filepath.Join(root, "dir")},
		{"目录权限删目录", []string{models.ScopeFilesDeleteDir}, "/docs/dir", http.StatusOK, filepath.Join(root, "dir"), ""},
		{"目录权限删文件", []string{models.ScopeFilesDeleteDir}, "/docs/file.txt", http.StatusForbidden, "", filepath.Join(root, "file.txt")},
		{"无权限删文件", nil, "/docs/file.txt", http.StatusForbidden, "", filepath.Join(root, "file.txt")},
		{"目标不存在", []string{models.ScopeFilesDelete}, "/docs/missing.txt", http.StatusNotFound, "", ""},
		{"删除根目录", []string{models.ScopeFilesDeleteDir}, "/docs", http.StatusBadRequest, "", filepath.Join(root, "dir")},
		{"非法路径", []string{models.ScopeFilesDeleteDir}, "/docs/../etc", http.StatusBadRequest, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prepare(t)
			c, w := newTestContext(http.MethodDelete, "/?path="+tc.path, tc.scopes)
			h.DeleteFile(c)
			if w.Code != tc.status {
				t.Fatalf("期望 %d，实际 %d，响应 %s", tc.status, w.Code, w.Body.String())
			}
			if tc.expectDeleted != "" {
				if _, err := os.Stat(tc.expectDeleted); !os.IsNotExist(err) {
					t.Fatalf("目标 %s 应被删除，实际仍存在或检查失败: %v", tc.expectDeleted, err)
				}
			}
			if tc.mustExist != "" {
				if _, err := os.Stat(tc.mustExist); err != nil {
					t.Fatalf("目标 %s 不应被删除: %v", tc.mustExist, err)
				}
			}
		})
	}
}
