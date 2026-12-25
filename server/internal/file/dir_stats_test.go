package file

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fuzhan/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestDirStatsHandler 验证目录子树统计：只统计目录内部条目，目录自身与
// 其他目录下的同级条目不计入，且返回子目录数、文件数与总大小。
func TestDirStatsHandler(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.FileRecordPublic{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			sqlDB.Close()
		}
	})

	now := time.Now()
	records := []models.FileRecordPublic{
		{FileRecordBase: models.FileRecordBase{FileName: "src", FilePath: "/src", RootName: "docs", FullPath: "/docs/src", IsDir: true, Status: models.FileStatusActive, ModTime: now, LastSyncedAt: now}},
		{FileRecordBase: models.FileRecordBase{FileName: "inner", FilePath: "/src/inner", RootName: "docs", FullPath: "/docs/src/inner", IsDir: true, Status: models.FileStatusActive, ModTime: now, LastSyncedAt: now}},
		{FileRecordBase: models.FileRecordBase{FileName: "a.txt", FilePath: "/src/a.txt", RootName: "docs", FullPath: "/docs/src/a.txt", FileSize: 10, Status: models.FileStatusActive, ModTime: now, LastSyncedAt: now}},
		{FileRecordBase: models.FileRecordBase{FileName: "b.txt", FilePath: "/src/inner/b.txt", RootName: "docs", FullPath: "/docs/src/inner/b.txt", FileSize: 20, Status: models.FileStatusActive, ModTime: now, LastSyncedAt: now}},
		// 不在统计范围内的条目
		{FileRecordBase: models.FileRecordBase{FileName: "other.txt", FilePath: "/other.txt", RootName: "docs", FullPath: "/docs/other.txt", FileSize: 100, Status: models.FileStatusActive, ModTime: now, LastSyncedAt: now}},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("创建索引记录失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/stats", (&FileHandlers{DB: db}).DirStatsHandler)

	req := httptest.NewRequest(http.MethodPost, "/stats", strings.NewReader(`{"paths":["docs/src"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("状态码不符: %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			DirCount  int64 `json:"dir_count"`
			FileCount int64 `json:"file_count"`
			TotalSize int64 `json:"total_size"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, w.Body.String())
	}
	if !resp.Success || resp.Data.DirCount != 1 || resp.Data.FileCount != 2 || resp.Data.TotalSize != 30 {
		t.Fatalf("统计结果不符: %+v body=%s", resp.Data, w.Body.String())
	}
}
