package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/monitor"
	"fuzhan/internal/repositories"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// getMonitorTestDB 创建测试数据库（复用 recent_handler_test 的逻辑）
func getMonitorTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("创建测试数据库失败: %v", err)
	}
	// 访问统计的活跃用户查询会按 role 过滤 users 表（管理员排除），故一并迁移。
	if err := db.AutoMigrate(&models.OperationRecord{}, &models.FileRecordPublic{}, &models.User{}); err != nil {
		t.Fatalf("迁移数据库失败: %v", err)
	}
	return db
}

// TestMonitorHandler_Storage 测试存储统计
func TestMonitorHandler_Storage(t *testing.T) {
	db := getMonitorTestDB(t)
	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/storage", handler.Storage)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/storage", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	if response["success"] != true {
		t.Error("期望 success 为 true")
	}

	data, ok := response["data"].(map[string]interface{})
	if !ok {
		t.Fatal("data 应为对象")
	}

	if data["total_space"] == nil {
		t.Error("total_space 字段应存在")
	}
	if data["used_space"] == nil {
		t.Error("used_space 字段应存在")
	}
	if data["roots"] == nil {
		t.Error("roots 字段应存在")
	}
}

// TestMonitorHandler_Access 测试访问统计
func TestMonitorHandler_Access(t *testing.T) {
	db := getMonitorTestDB(t)
	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/access", handler.Access)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/access", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	if response["success"] != true {
		t.Error("期望 success 为 true")
	}

	data, ok := response["data"].(map[string]interface{})
	if !ok {
		t.Fatal("data 应为对象")
	}

	if data["total_requests"] == nil {
		t.Error("total_requests 字段应存在")
	}
	if data["active_users"] == nil {
		t.Error("active_users 字段应存在")
	}
}

// TestMonitorHandler_Access_WithRecords 测试有记录时的访问统计
func TestMonitorHandler_Access_WithRecords(t *testing.T) {
	db := getMonitorTestDB(t)

	// 添加测试记录
	records := []models.OperationRecord{
		{Action: "upload", FileName: "test1.txt", UserID: "user1"},
		{Action: "download", FileName: "test2.txt", UserID: "user1"},
		{Action: "upload", FileName: "test3.txt", UserID: "user2"},
	}
	for i := range records {
		db.Create(&records[i])
	}

	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/access", handler.Access)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/access", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	data, ok := response["data"].(map[string]interface{})
	if !ok {
		t.Fatal("data 应为对象")
	}

	// 验证统计数据
	totalRequests, ok := data["total_requests"].(float64)
	if !ok {
		t.Error("total_requests 应为数字")
	}
	if totalRequests != 3 {
		t.Errorf("期望 total_requests 为 3，实际 %v", totalRequests)
	}
}

// TestMonitorHandler_Keywords 测试关键词统计
func TestMonitorHandler_Keywords(t *testing.T) {
	db := getMonitorTestDB(t)
	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/keywords", handler.Keywords)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/keywords", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	if response["success"] != true {
		t.Error("期望 success 为 true")
	}
}

// TestMonitorHandler_Keywords_WithSearchRecords 测试有搜索记录时的关键词统计
func TestMonitorHandler_Keywords_WithSearchRecords(t *testing.T) {
	db := getMonitorTestDB(t)

	// 添加搜索记录（热门关键词只统计 web 渠道）
	records := []models.OperationRecord{
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "report", FileName: ""},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "report", FileName: ""},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "invoice", FileName: ""},
	}
	for i := range records {
		db.Create(&records[i])
	}

	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/keywords", handler.Keywords)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/keywords", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	data, ok := response["data"].([]interface{})
	if !ok {
		t.Fatal("data 应为数组")
	}

	if len(data) != 2 {
		t.Errorf("期望 2 个关键词，实际 %d", len(data))
	}

	// 验证排序（report 出现 2 次应在首位）
	if len(data) > 0 {
		first, ok := data[0].(map[string]interface{})
		if ok && first["word"] != "report" {
			t.Errorf("期望第一个关键词为 report，实际 %v", first["word"])
		}
	}
}

// TestMonitorHandler_RecentKeywords 测试最近关键词
func TestMonitorHandler_RecentKeywords(t *testing.T) {
	db := getMonitorTestDB(t)
	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/recent", handler.RecentKeywords)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/recent", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	if response["success"] != true {
		t.Error("期望 success 为 true")
	}
}

// TestMonitorHandler_Rankings 测试排行榜
func TestMonitorHandler_Rankings(t *testing.T) {
	db := getMonitorTestDB(t)
	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/rankings", handler.Rankings)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/rankings", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	if response["success"] != true {
		t.Error("期望 success 为 true")
	}

	data, ok := response["data"].(map[string]interface{})
	if !ok {
		t.Fatal("data 应为对象")
	}

	if data["recent_uploads"] == nil {
		t.Error("recent_uploads 字段应存在")
	}
	if data["recent_downloads"] == nil {
		t.Error("recent_downloads 字段应存在")
	}
}

// TestMonitorHandler_Rankings_WithRecords 测试有记录时的排行榜
func TestMonitorHandler_Rankings_WithRecords(t *testing.T) {
	db := getMonitorTestDB(t)

	// 添加上传和下载记录（RootName/FilePath 需与下方索引匹配，避免被"文件存在"过滤排除）
	records := []models.OperationRecord{
		{Action: "upload", RootName: "root", FilePath: "test1.txt", FileName: "test1.txt"},
		{Action: "download", RootName: "root", FilePath: "test2.txt", FileName: "test2.txt"},
		{Action: "upload", RootName: "root", FilePath: "test3.txt", FileName: "test3.txt"},
	}
	for i := range records {
		db.Create(&records[i])
	}

	// 对应用户文件索引需存在，否则会被"文件存在"过滤排除
	indexFiles := []models.FileRecordPublic{
		{FileRecordBase: models.FileRecordBase{RootName: "root", FilePath: "/test1.txt", FileName: "test1.txt", FileSize: 1, LastSyncedAt: time.Now()}},
		{FileRecordBase: models.FileRecordBase{RootName: "root", FilePath: "/test2.txt", FileName: "test2.txt", FileSize: 1, LastSyncedAt: time.Now()}},
		{FileRecordBase: models.FileRecordBase{RootName: "root", FilePath: "/test3.txt", FileName: "test3.txt", FileSize: 1, LastSyncedAt: time.Now()}},
	}
	for _, f := range indexFiles {
		db.Create(&f)
	}

	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/rankings", handler.Rankings)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/monitor/rankings", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("期望状态码 200，实际 %d", w.Code)
	}

	var response map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &response)

	data, ok := response["data"].(map[string]interface{})
	if !ok {
		t.Fatal("data 应为对象")
	}

	uploads, ok := data["recent_uploads"].([]interface{})
	if !ok {
		t.Fatal("recent_uploads 应为数组")
	}
	if len(uploads) != 2 {
		t.Errorf("期望 2 条上传记录，实际 %d", len(uploads))
	}

	downloads, ok := data["recent_downloads"].([]interface{})
	if !ok {
		t.Fatal("recent_downloads 应为数组")
	}
	if len(downloads) != 1 {
		t.Errorf("期望 1 条下载记录，实际 %d", len(downloads))
	}
}

// TestHotDownloads_UsesDownloadCount 验证热门下载直接读取索引表冗余列 download_count_web：
// 只返回活跃、非目录且 download_count_web>0 的文件；软删除、已删除状态、0 次下载均不出现；
// 展示信息（名称/路径/备注/大小/上传时间）取自索引表当前值，改名后仍指向最新路径。
func TestHotDownloads_UsesDownloadCount(t *testing.T) {
	db := getMonitorTestDB(t)
	baseTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	mk := func(name string, count int64, status models.FileStatus, isDir bool) *models.FileRecordPublic {
		rec := &models.FileRecordPublic{FileRecordBase: models.FileRecordBase{
			FileName: name, FilePath: "/" + name, RootName: "docs", FullPath: "/docs/" + name,
			FileSize: 100, DownloadCount: count, DownloadCountWeb: count, IsDir: isDir, Status: status, CreatedAt: baseTime,
		}}
		if err := db.Create(rec).Error; err != nil {
			t.Fatalf("创建索引记录失败: %v", err)
		}
		return rec
	}
	recA := mk("a.txt", 3, models.FileStatusActive, false)
	mk("b.txt", 2, models.FileStatusActive, false)
	mk("c.txt", 1, models.FileStatusActive, false)
	mk("zero.txt", 0, models.FileStatusActive, false)            // 0 次下载不进榜
	mk("dir", 5, models.FileStatusActive, true)                  // 目录不进榜
	mk("deleted.txt", 6, models.FileStatusDeleted, false)        // 已删除状态不进榜
	recGone := mk("gone.txt", 4, models.FileStatusActive, false) // 软删除不进榜
	if err := db.Delete(recGone).Error; err != nil {
		t.Fatalf("软删除索引记录失败: %v", err)
	}
	// 移动/重命名 + 覆盖上传后，索引表记录的是当前路径、备注与大小
	if err := db.Model(&recA).Updates(map[string]interface{}{
		"file_name": "a-renamed.txt", "file_path": "/a-renamed.txt",
		"full_path": "/docs/a-renamed.txt", "file_size": 200, "notes": "备注A",
	}).Error; err != nil {
		t.Fatalf("更新索引记录失败: %v", err)
	}

	svc := services.NewMonitorService(repositories.NewRecordRepository(db), db)
	res, err := svc.GetHotDownloads(context.Background(), 1, 20)
	if err != nil {
		t.Fatalf("获取热门下载失败: %v", err)
	}
	if res.Total != 3 {
		t.Errorf("期望 3 个热门文件（0 次/目录/已删除/软删除均不计），实际 %d", res.Total)
	}
	if len(res.Records) != 3 {
		t.Fatalf("期望 3 条记录，实际 %d", len(res.Records))
	}

	a := res.Records[0]
	if a.FullPath != "/docs/a-renamed.txt" || a.FileName != "a-renamed.txt" {
		t.Errorf("应按索引表当前值展示，实际 %s / %s", a.FullPath, a.FileName)
	}
	if a.Count != 3 {
		t.Errorf("A 期望 3 次下载，实际 %d", a.Count)
	}
	if a.Notes != "备注A" {
		t.Errorf("A 期望备注 备注A，实际 %q", a.Notes)
	}
	if a.FileSize != 200 {
		t.Errorf("A 期望按索引表回填大小 200，实际 %d", a.FileSize)
	}
	if !a.UploadTime.Equal(baseTime) {
		t.Errorf("A 期望上传时间 %v，实际 %v", baseTime, a.UploadTime)
	}
	if res.Records[1].FullPath != "/docs/b.txt" || res.Records[1].Count != 2 {
		t.Errorf("B 期望 /docs/b.txt 2 次，实际 %s %d", res.Records[1].FullPath, res.Records[1].Count)
	}
	if res.Records[2].FullPath != "/docs/c.txt" || res.Records[2].Count != 1 {
		t.Errorf("C 期望 /docs/c.txt 1 次，实际 %s %d", res.Records[2].FullPath, res.Records[2].Count)
	}

	// 分页按 download_count 降序 + id 升序稳定推进：不重复、不漏项
	seen := make(map[string]bool)
	for page := 1; page <= 3; page++ {
		pr, err := svc.GetHotDownloads(context.Background(), page, 1)
		if err != nil {
			t.Fatalf("分页查询失败: %v", err)
		}
		if pr.Total != 3 {
			t.Errorf("第 %d 页总数期望 3，实际 %d", page, pr.Total)
		}
		if len(pr.Records) != 1 {
			t.Fatalf("第 %d 页期望 1 条，实际 %d", page, len(pr.Records))
		}
		if seen[pr.Records[0].FullPath] {
			t.Errorf("第 %d 页重复返回 %s", page, pr.Records[0].FullPath)
		}
		seen[pr.Records[0].FullPath] = true
	}
	if len(seen) != 3 {
		t.Errorf("分页应覆盖 3 个文件，实际 %d", len(seen))
	}
}

// TestHotDownloads_EqualCountStableOrder 验证下载次数相同时的分页稳定性：
// 次序按 id 升序决定，跨页不会重复或漏项。
func TestHotDownloads_EqualCountStableOrder(t *testing.T) {
	db := getMonitorTestDB(t)

	recs := []models.FileRecordPublic{
		{FileRecordBase: models.FileRecordBase{FileName: "x.txt", FilePath: "/x.txt", RootName: "r", FullPath: "/r/x.txt", FileSize: 1, DownloadCount: 1, DownloadCountWeb: 1, Status: models.FileStatusActive}},
		{FileRecordBase: models.FileRecordBase{FileName: "y.txt", FilePath: "/y.txt", RootName: "r", FullPath: "/r/y.txt", FileSize: 1, DownloadCount: 1, DownloadCountWeb: 1, Status: models.FileStatusActive}},
	}
	for i := range recs {
		if err := db.Create(&recs[i]).Error; err != nil {
			t.Fatalf("创建索引记录失败: %v", err)
		}
	}

	svc := services.NewMonitorService(repositories.NewRecordRepository(db), db)
	seen := make(map[string]bool)
	for page := 1; page <= 2; page++ {
		res, err := svc.GetHotDownloads(context.Background(), page, 1)
		if err != nil {
			t.Fatalf("分页查询失败: %v", err)
		}
		if len(res.Records) != 1 {
			t.Fatalf("第 %d 页期望 1 条，实际 %d", page, len(res.Records))
		}
		if seen[res.Records[0].FullPath] {
			t.Errorf("第 %d 页重复返回 %s", page, res.Records[0].FullPath)
		}
		seen[res.Records[0].FullPath] = true
	}
	if len(seen) != 2 {
		t.Errorf("期望覆盖 2 个文件，实际 %d", len(seen))
	}
}

// TestKeywords_WindowOrderingAndLimit 验证热门搜索词的统计口径：
// 仅统计近 keywordWindowDays（7）天内的 search 记录，按出现次数降序、词序升序；
// 窗口外的历史搜索、空关键词、非 search 操作一律不计；limit 超出上限时被收敛。
func TestKeywords_WindowOrderingAndLimit(t *testing.T) {
	db := getMonitorTestDB(t)
	now := utils.Now()

	ops := []models.OperationRecord{
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "report", CreatedAt: now},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "report", CreatedAt: now},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "invoice", CreatedAt: now},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "alpha", CreatedAt: now},
		// 窗口外（8 天前）：不应计入
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "legacy", CreatedAt: now.AddDate(0, 0, -8)},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "legacy", CreatedAt: now.AddDate(0, 0, -8)},
		// 空关键词与非搜索操作：不应计入
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "", CreatedAt: now},
		{Action: "download", Channel: models.ChannelWeb, SearchQuery: "report", CreatedAt: now},
		// 非 web 渠道的搜索：不应计入
		{Action: "search", Channel: models.ChannelOpenAPI, SearchQuery: "report", CreatedAt: now},
	}
	for i := range ops {
		if err := db.Create(&ops[i]).Error; err != nil {
			t.Fatalf("创建操作记录失败: %v", err)
		}
	}

	svc := services.NewMonitorService(repositories.NewRecordRepository(db), db)
	got, err := svc.GetKeywords(context.Background(), 20)
	if err != nil {
		t.Fatalf("获取关键词统计失败: %v", err)
	}

	want := []services.KeywordStat{
		{Word: "report", Count: 2},
		{Word: "alpha", Count: 1},
		{Word: "invoice", Count: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("期望 %d 个关键词，实际 %d: %+v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 个关键词期望 %+v，实际 %+v", i, want[i], got[i])
		}
	}

	// limit 正常生效
	limited, err := svc.GetKeywords(context.Background(), 1)
	if err != nil {
		t.Fatalf("获取关键词统计失败: %v", err)
	}
	if len(limited) != 1 || limited[0].Word != "report" {
		t.Errorf("limit=1 期望仅返回 report，实际 %+v", limited)
	}

	// limit 超出上限/非法值时收敛到合法范围（不返回空）
	for _, l := range []int{0, -1, 10000} {
		res, err := svc.GetKeywords(context.Background(), l)
		if err != nil {
			t.Fatalf("limit=%d 获取关键词统计失败: %v", l, err)
		}
		if len(res) != len(want) {
			t.Errorf("limit=%d 期望 %d 个关键词，实际 %d", l, len(want), len(res))
		}
	}
}

// TestKeywords_CaseInsensitiveMerge 验证关键词按小写归一化统计：
// MySQL 默认排序规则大小写不敏感，SQLite/PostgreSQL 敏感，归一化后三库结果一致。
func TestKeywords_CaseInsensitiveMerge(t *testing.T) {
	db := getMonitorTestDB(t)
	now := utils.Now()
	for _, q := range []string{"NASA", "nasa"} {
		op := models.OperationRecord{Action: "search", Channel: models.ChannelWeb, SearchQuery: q, CreatedAt: now}
		if err := db.Create(&op).Error; err != nil {
			t.Fatalf("创建操作记录失败: %v", err)
		}
	}

	svc := services.NewMonitorService(repositories.NewRecordRepository(db), db)
	got, err := svc.GetKeywords(context.Background(), 10)
	if err != nil {
		t.Fatalf("获取关键词统计失败: %v", err)
	}
	if len(got) != 1 || got[0].Word != "nasa" || got[0].Count != 2 {
		t.Errorf("期望合并为 {nasa 2}，实际 %+v", got)
	}
}

// TestMonitorHandler_AllEndpoints 测试所有端点同时访问
func TestMonitorHandler_AllEndpoints(t *testing.T) {
	db := getMonitorTestDB(t)
	recordRepo := repositories.NewRecordRepository(db)
	handler := monitor.NewHandler(services.NewMonitorService(recordRepo, db))

	router := gin.New()
	router.GET("/api/v1/web/monitor/storage", handler.Storage)
	router.GET("/api/v1/web/monitor/access", handler.Access)
	router.GET("/api/v1/web/monitor/keywords", handler.Keywords)
	router.GET("/api/v1/web/monitor/recent", handler.RecentKeywords)
	router.GET("/api/v1/web/monitor/rankings", handler.Rankings)

	endpoints := []struct {
		path string
		name string
	}{
		{"/api/v1/web/monitor/storage", "Storage"},
		{"/api/v1/web/monitor/access", "Access"},
		{"/api/v1/web/monitor/keywords", "Keywords"},
		{"/api/v1/web/monitor/recent", "RecentKeywords"},
		{"/api/v1/web/monitor/rankings", "Rankings"},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, ep.path, nil)
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Errorf("%s: 期望状态码 200，实际 %d", ep.name, w.Code)
			}

			var response map[string]interface{}
			json.Unmarshal(w.Body.Bytes(), &response)

			if response["success"] != true {
				t.Errorf("%s: 期望 success 为 true", ep.name)
			}
		})
	}
}
