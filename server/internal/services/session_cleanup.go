package services

import (
	"context"
	"fmt"
	"os"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"

	"gorm.io/gorm"
)

// cleanupBatchSize 清理类操作的批量大小：单条语句的参数与写锁持有时间都在此控制。
const cleanupBatchSize = 500

// applyCleanupType 将清理查询限定到本服务负责的上传类型。
// 公开服务需同时覆盖公开与历史无类型的遗留会话。
func (s *UploadSessionService) applyCleanupType(q *gorm.DB) *gorm.DB {
	if s.targetType == models.TargetTypeRegular {
		return q.Where("target_type IN (?, '')", models.TargetTypeRegular)
	}
	return q.Where("target_type = ?", s.targetType)
}

// sessionIDBatch 返回 sessions[start:start+cleanupBatchSize] 的 ID 列表。
func sessionIDBatch(sessions []models.UploadSession, start int) []uint {
	end := start + cleanupBatchSize
	if end > len(sessions) {
		end = len(sessions)
	}
	ids := make([]uint, 0, end-start)
	for _, sess := range sessions[start:end] {
		ids = append(ids, sess.ID)
	}
	return ids
}

// CleanupExpired 清理过期会话（仅清理归属本服务 targetType 的会话）
func (s *UploadSessionService) CleanupExpired() (int, error) {
	var sessions []models.UploadSession
	now := utils.Now()

	expiredQuery := s.db.Where("status IN ? AND expired_at < ?",
		[]models.UploadStatus{
			models.UploadStatusPending,
			models.UploadStatusInProgress,
			models.UploadStatusFailed,
		}, now).Scopes(s.applyCleanupType)
	if err := expiredQuery.Find(&sessions).Error; err != nil {
		return 0, fmt.Errorf("查询过期会话失败: %w", err)
	}

	// 清理已完成的旧会话（保留1小时）：分片与会话都按批删除
	var completedSessions []models.UploadSession
	completedThreshold := now.Add(-1 * time.Hour)
	if err := s.db.Where("status = ? AND updated_at < ?",
		models.UploadStatusCompleted, completedThreshold).Scopes(s.applyCleanupType).Find(&completedSessions).Error; err != nil {
		utils.Error("查询已完成会话失败", utils.Err(err))
	} else {
		for i := 0; i < len(completedSessions); i += cleanupBatchSize {
			ids := sessionIDBatch(completedSessions, i)
			if err := s.chunkRepo.DeleteBySessionIDs(ids); err != nil {
				utils.Error("批量删除已完成会话分片失败", utils.Int("count", len(ids)), utils.Err(err))
			}
			if err := s.sessionRepo.DeleteBatch(ids); err != nil {
				utils.Error("批量删除已完成会话失败", utils.Int("count", len(ids)), utils.Err(err))
			}
		}
		if len(completedSessions) > 0 {
			utils.Info("已清理已完成会话", utils.Int("count", len(completedSessions)))
		}
	}

	// 物理文件逐个清理：远端后端清理整个分片目录，本地后端删除 uploading 临时文件（无法批量）
	for _, session := range sessions {
		if IsRemoteSession(&session) {
			if chunkDir, _, ok := s.storage.ChunkObjectPaths(&session, 0); ok {
				if st, sok := s.storageFor(&session); sok {
					if rmErr := st.RemoveAll(context.Background(), chunkDir); rmErr != nil {
						utils.Error("清理会话远端分片失败", utils.Int("session_id", int(session.ID)), utils.Err(rmErr))
					}
				}
			}
		} else if _, uploadingPath, perr := s.storage.Paths(&session); perr == nil {
			if rmErr := os.Remove(uploadingPath); rmErr != nil && !os.IsNotExist(rmErr) {
				utils.Error("清理会话文件失败", utils.Int("session_id", int(session.ID)), utils.Err(rmErr))
			}
		}
	}

	// 状态与分片记录按批更新/删除，避免逐条事务的写放大
	cleanedCount := 0
	for i := 0; i < len(sessions); i += cleanupBatchSize {
		ids := sessionIDBatch(sessions, i)
		if err := s.sessionRepo.UpdateStatusBatch(ids, models.UploadStatusExpired); err != nil {
			utils.Error("批量更新会话状态失败", utils.Int("count", len(ids)), utils.Err(err))
			continue
		}
		if err := s.chunkRepo.DeleteBySessionIDs(ids); err != nil {
			utils.Error("批量删除分片记录失败", utils.Int("count", len(ids)), utils.Err(err))
		}
		cleanedCount += len(ids)
	}

	if cleanedCount > 0 {
		utils.Info("已清理过期上传会话", utils.Int("count", cleanedCount))
	}

	return cleanedCount, nil
}
