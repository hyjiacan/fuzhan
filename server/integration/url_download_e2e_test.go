package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fuzhan/internal/admin"
	"fuzhan/internal/constants"
	"fuzhan/internal/message"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func getE2EDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("创建测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.URLDownloadTask{}, &models.Message{}); err != nil {
		t.Fatalf("迁移数据库失败: %v", err)
	}
	return db
}

// newMessageService 构造测试用消息服务（去重窗口 5 分钟、保留 90 天）
func newMessageService(db *gorm.DB) *message.Service {
	return message.NewService(db, 5*time.Minute, 90*24*time.Hour)
}

// TestURLDownloadE2E_FullFlow 端到端测试：通知 + 管理员管理
func TestURLDownloadE2E_FullFlow(t *testing.T) {
	db := getE2EDB(t)
	repo := repositories.NewURLDownloadTaskRepository(db)

	// 创建各状态的任务（模拟 worker 创建的记录）
	now := time.Now()
	tasks := []models.URLDownloadTask{
		{
			ID:              "e2e-completed-1",
			URL:             "https://example.com/doc.pdf",
			FileName:        "doc.pdf",
			Status:          models.URLDownloadStatusCompleted,
			FileSize:        1024000,
			DownloadedBytes: 1024000,
			StorageType:     models.URLDownloadStorageTemp,
			Notified:        false,
			CreatedAt:       now.Add(-10 * time.Minute),
			CompletedAt:     &now,
		},
		{
			ID:              "e2e-failed-1",
			URL:             "https://example.com/bigfile.iso",
			FileName:        "bigfile.iso",
			Status:          models.URLDownloadStatusFailed,
			FileSize:        1073741824,
			DownloadedBytes: 524288000,
			StorageType:     models.URLDownloadStorageRegular,
			ErrorMessage:    "连接超时: 下载速度过慢",
			Notified:        false,
			CreatedAt:       now.Add(-30 * time.Minute),
		},
		{
			ID:          "e2e-pending-1",
			URL:         "https://example.com/patch.zip",
			FileName:    "patch.zip",
			Status:      models.URLDownloadStatusPending,
			FileSize:    51200,
			StorageType: models.URLDownloadStoragePrivate,
			Notified:    false,
			CreatedAt:   now,
		},
		{
			ID:              "e2e-downloading-1",
			URL:             "https://example.com/movie.mp4",
			FileName:        "movie.mp4",
			Status:          models.URLDownloadStatusDownloading,
			FileSize:        2147483648,
			DownloadedBytes: 1073741824,
			StorageType:     models.URLDownloadStorageTemp,
			Notified:        false,
			CreatedAt:       now,
		},
	}
	for _, tsk := range tasks {
		if err := repo.Create(&tsk); err != nil {
			t.Fatalf("创建测试任务失败: %v", err)
		}
	}

	t.Run("消息中心流程", func(t *testing.T) {
		svc := newMessageService(db)
		handler := message.NewHandler(svc)

		router := gin.New()
		// 模拟已登录用户 user-a 的上下文
		router.Use(func(c *gin.Context) {
			c.Set(string(constants.ContextKeyUserUUID), "user-a")
			c.Next()
		})
		router.GET("/api/v1/web/messages", handler.List)
		router.GET("/api/v1/web/messages/unread-count", handler.UnreadCount)
		router.POST("/api/v1/web/messages/read", handler.MarkRead)

		// 投递 2 条个人消息（URL 下载完成/失败）
		for _, m := range []*models.Message{
			{
				Category: models.MessageCategoryURLDownload,
				Level:    models.MessageLevelInfo,
				Audience: models.MessageAudienceUser,
				UserID:   "user-a",
				Title:    "URL 下载完成：doc.pdf",
			},
			{
				Category: models.MessageCategoryURLDownload,
				Level:    models.MessageLevelWarning,
				Audience: models.MessageAudienceUser,
				UserID:   "user-a",
				Title:    "URL 下载失败：bigfile.iso",
			},
		} {
			if _, err := svc.Publish(m); err != nil {
				t.Fatalf("投递消息失败: %v", err)
			}
		}

		t.Run("获取消息列表", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/web/messages", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("期望 200，实际 %d", w.Code)
			}
			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					List   []models.Message `json:"list"`
					Total  int64            `json:"total"`
					Unread int64            `json:"unread"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON 解析失败: %v", err)
			}
			if !resp.Success {
				t.Fatal("期望 success 为 true")
			}
			if resp.Data.Total != 2 || len(resp.Data.List) != 2 {
				t.Errorf("期望 2 条消息，实际 total=%d len=%d", resp.Data.Total, len(resp.Data.List))
			}
			if resp.Data.Unread != 2 {
				t.Errorf("期望 2 条未读，实际 %d", resp.Data.Unread)
			}
		})

		t.Run("未读数量统计", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/web/messages/unread-count", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					Unread     int64            `json:"unread"`
					ByCategory map[string]int64 `json:"by_category"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON 解析失败: %v", err)
			}
			if resp.Data.Unread != 2 {
				t.Errorf("期望未读 2 条，实际 %d", resp.Data.Unread)
			}
			if resp.Data.ByCategory[models.MessageCategoryURLDownload] != 2 {
				t.Errorf("期望 url_download 分类未读 2 条，实际 %d", resp.Data.ByCategory[models.MessageCategoryURLDownload])
			}
		})

		t.Run("标记全部已读", func(t *testing.T) {
			body := `{"all":true}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/web/messages/read", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON 解析失败: %v", err)
			}
			if !resp.Success {
				t.Fatal("标记已读失败")
			}

			var unread int64
			db.Model(&models.Message{}).Where("is_read = ?", false).Count(&unread)
			if unread != 0 {
				t.Errorf("期望 0 条未读，实际 %d", unread)
			}
		})

		t.Run("他人消息不可见", func(t *testing.T) {
			if _, err := svc.Publish(&models.Message{
				Category: models.MessageCategoryURLDownload,
				Level:    models.MessageLevelInfo,
				Audience: models.MessageAudienceUser,
				UserID:   "user-b",
				Title:    "URL 下载完成：other.pdf",
			}); err != nil {
				t.Fatalf("投递消息失败: %v", err)
			}

			items, total, _, err := svc.List(message.UserScope("user-a"), message.Query{Page: 1, PageSize: 20})
			if err != nil {
				t.Fatalf("查询消息失败: %v", err)
			}
			if total != 2 || len(items) != 2 {
				t.Errorf("user-a 只应看到自己的 2 条消息，实际 total=%d len=%d", total, len(items))
			}
		})
	})

	t.Run("匿名消息合并流程", func(t *testing.T) {
		svc := newMessageService(db)

		if _, err := svc.Publish(&models.Message{
			Category: models.MessageCategoryURLDownload,
			Level:    models.MessageLevelInfo,
			Audience: models.MessageAudienceUser,
			UserID:   "anonymous-merge-id",
			Title:    "URL 下载完成：anon.pdf",
		}); err != nil {
			t.Fatalf("投递消息失败: %v", err)
		}

		if err := svc.MergeAnonymous("anonymous-merge-id", "user-merged"); err != nil {
			t.Fatalf("合并匿名消息失败: %v", err)
		}

		_, total, _, err := svc.List(message.UserScope("user-merged"), message.Query{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("查询消息失败: %v", err)
		}
		if total != 1 {
			t.Errorf("合并后应归属到登录用户，期望 1 条，实际 %d", total)
		}

		t.Run("未认证合并静默成功", func(t *testing.T) {
			handler := message.NewHandler(svc)
			router := gin.New()
			router.POST("/api/v1/web/messages/merge", handler.MergeAnonymous)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/web/messages/merge", nil)
			req.Header.Set("X-Anonymous-ID", "anonymous-merge-id")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Errorf("合并未认证请求应返回 200，实际返回 %d", w.Code)
			}
		})
	})

	t.Run("管理员管理流程", func(t *testing.T) {
		adminHandler := admin.NewURLDownloadHandler(db)

		router := gin.New()
		router.GET("/admin/url-tasks", adminHandler.ListURLTasks)
		router.POST("/admin/url-tasks/:id/retry", adminHandler.RetryURLTask)
		router.DELETE("/admin/url-tasks/:id", adminHandler.DeleteURLTask)

		// 1. 列表查询 - 全部
		t.Run("获取所有任务列表", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin/url-tasks?page=1&page_size=10", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					Items []models.URLDownloadTask `json:"items"`
					Total int64                    `json:"total"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON 解析失败: %v", err)
			}
			if !resp.Success {
				t.Fatal("列表查询失败")
			}
			if resp.Data.Total != 4 {
				t.Errorf("期望 4 个任务，实际 %d", resp.Data.Total)
			}
		})

		// 2. 按状态过滤
		t.Run("按状态过滤", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin/url-tasks?status=failed", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					Items []models.URLDownloadTask `json:"items"`
					Total int64                    `json:"total"`
				} `json:"data"`
			}
			json.Unmarshal(w.Body.Bytes(), &resp)
			if resp.Data.Total != 1 {
				t.Errorf("期望 1 个失败任务，实际 %d", resp.Data.Total)
			}
		})

		// 3. 重试失败任务
		t.Run("重试失败任务", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/admin/url-tasks/e2e-failed-1/retry", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
			}
			json.Unmarshal(w.Body.Bytes(), &resp)
			if !resp.Success {
				t.Fatal("重试失败")
			}

			// 验证状态重置
			var task models.URLDownloadTask
			db.First(&task, "id = ?", "e2e-failed-1")
			if task.Status != models.URLDownloadStatusPending {
				t.Errorf("期望状态 pending，实际 %s", task.Status)
			}
			if task.ErrorMessage != "" {
				t.Error("重试后错误消息应清空")
			}
			if task.DownloadedBytes != 0 {
				t.Error("重试后下载字节应重置为 0")
			}
		})

		// 4. 重试非失败任务（应拒绝）
		t.Run("重试非失败任务应拒绝", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/admin/url-tasks/e2e-pending-1/retry", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			if w.Code != http.StatusBadRequest {
				t.Errorf("期望 400，实际 %d", w.Code)
			}
		})

		// 5. 删除任务
		t.Run("删除任务", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete, "/admin/url-tasks/e2e-completed-1", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
			}
			json.Unmarshal(w.Body.Bytes(), &resp)
			if !resp.Success {
				t.Fatal("删除失败")
			}

			// 验证已删除
			var count int64
			db.Model(&models.URLDownloadTask{}).Where("id = ?", "e2e-completed-1").Count(&count)
			if count != 0 {
				t.Error("任务应已被删除")
			}
		})

		// 6. 删除不存在任务
		t.Run("删除不存在任务返回 404", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete, "/admin/url-tasks/non-existent", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			if w.Code != http.StatusNotFound {
				t.Errorf("期望 404，实际 %d", w.Code)
			}
		})

		// 7. 验证最终状态
		t.Run("最终任务数量验证", func(t *testing.T) {
			var total int64
			db.Model(&models.URLDownloadTask{}).Count(&total)
			if total != 3 {
				t.Errorf("期望 3 个任务（删除了 1 个），实际 %d", total)
			}
		})
	})

	t.Run("空数据场景", func(t *testing.T) {
		emptyDB := getE2EDB(t)
		adminHandler := admin.NewURLDownloadHandler(emptyDB)
		messageHandler := message.NewHandler(newMessageService(emptyDB))

		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(string(constants.ContextKeyUserUUID), "empty-user")
			c.Next()
		})
		router.GET("/admin/url-tasks", adminHandler.ListURLTasks)
		router.GET("/api/v1/web/messages", messageHandler.List)

		t.Run("空任务列表", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin/url-tasks", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					Items []interface{} `json:"items"`
					Total int64         `json:"total"`
				} `json:"data"`
			}
			json.Unmarshal(w.Body.Bytes(), &resp)
			if !resp.Success {
				t.Fatal("空列表查询失败")
			}
			if resp.Data.Total != 0 {
				t.Errorf("期望 0 个任务，实际 %d", resp.Data.Total)
			}
			if len(resp.Data.Items) != 0 {
				t.Errorf("期望空数组，实际 %d 个", len(resp.Data.Items))
			}
		})

		t.Run("无消息", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/web/messages", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					List  []interface{} `json:"list"`
					Total int64         `json:"total"`
				} `json:"data"`
			}
			json.Unmarshal(w.Body.Bytes(), &resp)
			if !resp.Success {
				t.Fatal("消息查询失败")
			}
			if resp.Data.Total != 0 || len(resp.Data.List) != 0 {
				t.Errorf("期望空消息，实际 total=%d len=%d", resp.Data.Total, len(resp.Data.List))
			}
		})
	})
}

// TestURLDownloadE2E_MessageScope 测试消息中心的范围隔离与越权标记
func TestURLDownloadE2E_MessageScope(t *testing.T) {
	db := getE2EDB(t)
	svc := newMessageService(db)

	// 两个不同用户的个人消息
	msgs := []*models.Message{
		{
			Category: models.MessageCategoryURLDownload,
			Audience: models.MessageAudienceUser,
			UserID:   "user1",
			Title:    "URL 下载完成：a.txt",
		},
		{
			Category: models.MessageCategoryURLDownload,
			Audience: models.MessageAudienceUser,
			UserID:   "user2",
			Title:    "URL 下载完成：b.txt",
		},
	}
	for _, m := range msgs {
		if _, err := svc.Publish(m); err != nil {
			t.Fatalf("投递消息失败: %v", err)
		}
	}

	handler := message.NewHandler(svc)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(constants.ContextKeyUserUUID), "user1")
		c.Next()
	})
	router.POST("/api/v1/web/messages/read", handler.MarkRead)
	router.GET("/api/v1/web/messages", handler.List)

	t.Run("用户1不能标记用户2的消息", func(t *testing.T) {
		body := fmt.Sprintf(`{"ids":[%d]}`, msgs[1].ID)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/web/messages/read", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		var resp struct {
			Success bool `json:"success"`
		}
		json.Unmarshal(w.Body.Bytes(), &resp)
		if !resp.Success {
			t.Fatal("标记请求本身应成功（只是没有匹配记录被更新）")
		}

		// user2 的消息仍未被标记
		var other models.Message
		db.First(&other, msgs[1].ID)
		if other.Read {
			t.Error("用户2的消息不应被用户1标记为已读")
		}
	})

	t.Run("用户1只能看到自己的消息", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/web/messages", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				List  []models.Message `json:"list"`
				Total int64            `json:"total"`
			} `json:"data"`
		}
		json.Unmarshal(w.Body.Bytes(), &resp)
		if resp.Data.Total != 1 || len(resp.Data.List) != 1 {
			t.Errorf("期望只有 1 条自己的消息，实际 total=%d len=%d", resp.Data.Total, len(resp.Data.List))
		}
	})
}
