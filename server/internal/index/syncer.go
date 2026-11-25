package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/storage"
	"fuzhan/internal/utils"
	"gorm.io/gorm"
)

// FileIndexNotifier 文件名检索索引（如 Bluge 建议索引）的变更通知器。
// 文件记录增/删/改后同步更新检索索引，保证"搜索联想/拼写纠错"与文件记录目录一致。
// 可选注入：未设置时不产生任何副作用（不影响原有同步逻辑）。
type FileIndexNotifier interface {
	// IndexFile 新增或更新某条文件名的检索索引（幂等，按 fileID 覆盖）
	IndexFile(fileID int64, fileName string) error
	// Delete 删除某条文件名的检索索引（幂等）
	Delete(fileID int64) error
}

// Syncer 增量同步器
// 负责处理文件变更事件（上传、删除、移动），
// 将操作同步到 FileRecordPublic 索引表中。
type Syncer struct {
	db        *gorm.DB
	rootNames map[string]string
	storages  map[string]storage.Storage // rootName → Storage（远端后端注入）
	retryBase time.Duration              // 重试基期间隔
	maxRetry  int                        // 最大重试次数

	notifier FileIndexNotifier // 可选：检索索引变更通知
}

// NewSyncer 创建增量同步器
func NewSyncer(db *gorm.DB, rootNames map[string]string) *Syncer {
	return &Syncer{
		db:        db,
		rootNames: rootNames,
		retryBase: time.Second,
		maxRetry:  3,
	}
}

// SetFileIndexNotifier 设置检索索引变更通知器（可选）
func (s *Syncer) SetFileIndexNotifier(n FileIndexNotifier) {
	s.notifier = n
}

// SetStorages 注入公开多根目录的存储后端映射（rootName → Storage）。
func (s *Syncer) SetStorages(storages map[string]storage.Storage) {
	s.storages = storages
}

// storageFor 返回指定根目录的存储后端。远端后端（非 local）时 remote=true，
// 属性获取将通过 Storage.Stat 进行；本地后端（含未注入）保持 rootNames 物理路径语义。
// 与 Scanner.storageFor 语义一致。
func (s *Syncer) storageFor(rootName string) (storage.Storage, bool) {
	st, ok := s.storages[rootName]
	if !ok || st == nil || st.Kind() == "local" {
		return nil, false
	}
	return st, true
}

// statEntry 获取 rootName 下 filePath 的文件元信息。
// 本地后端用 os.Stat(物理路径)；远端后端用 Storage.Stat(逻辑路径)，
// 再将 StatInfo 包装为 objectFileInfo 以 os.FileInfo 语义返回。
func (s *Syncer) statEntry(rootName, filePath string) (os.FileInfo, error) {
	rootPath, ok := s.rootNames[rootName]
	if !ok {
		return nil, fmt.Errorf("根目录不存在: %s", rootName)
	}
	if st, remote := s.storageFor(rootName); remote {
		rel := "/" + strings.TrimPrefix(filePath, "/")
		si, err := st.Stat(context.Background(), rel)
		if err != nil {
			return nil, err
		}
		return objectFileInfo{storage.ObjectInfo{
			Name:    si.Name,
			Size:    si.Size,
			IsDir:   si.IsDir,
			ModTime: si.ModTime,
		}}, nil
	}
	fullPath := filepath.Join(rootPath, strings.TrimPrefix(filePath, "/"))
	return os.Stat(fullPath)
}

// SyncFile 上传/创建文件时同步索引
// 如果记录已存在（如覆盖上传），则更新字段；
// 如果记录不存在，则新建。
// rootName: 根目录名称
// filePath: 相对于公开根目录的路径
func (s *Syncer) SyncFile(rootName, filePath string) error {
	return s.withRetry(func() error {
		return s.syncFileOnce(rootName, filePath)
	})
}

// syncFileOnce 执行单次同步（不含重试）
func (s *Syncer) syncFileOnce(rootName, filePath string) error {
	info, err := s.statEntry(rootName, filePath)
	if err != nil {
		return fmt.Errorf("获取文件信息失败: %w", err)
	}

	now := utils.Now()
	modTime := info.ModTime()

	// 标准化路径分隔符
	dbPath := filepath.ToSlash(filePath)
	// 标准化 file_path：确保有前导 /，FullPath 格式：/rootName/path
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}

	// 记录 ID（新增或更新后），事务提交后同步检索索引
	var fileID int64

	// 串行化"查-建"：与扫描/哈希/一致性共用同一把后台写锁，避免同一路径
	// 被并发写入方各插一条（锁只包住写库，不包住上面的 stat 和下面的检索索引）
	release := lockWrite()

	err = s.db.Transaction(func(tx *gorm.DB) error {
		// === 写入 file_records_public ===
		var record models.FileRecordPublic
		// 优先命中 active 行：状态为 deleted 的历史行（deleted_at 为空）也会被默认作用域查到，
		// 若其 id 更小就会被 First 选中，再置为 active 会与"活跃路径唯一索引"冲突
		result := tx.Where("root_name = ? AND file_path = ?", rootName, dbPath).
			Order("CASE WHEN status = '" + string(models.FileStatusActive) + "' THEN 0 ELSE 1 END, id ASC").
			First(&record)

		if result.Error != nil {
			if result.Error == gorm.ErrRecordNotFound {
				rec := models.FileRecordPublic{
					FileRecordBase: models.FileRecordBase{
						FileName:     info.Name(),
						FilePath:     dbPath,
						RootName:     rootName,
						FullPath:     "/" + rootName + dbPath,
						FileSize:     fileSizeFromInfo(info),
						IsDir:        info.IsDir(),
						ModTime:      modTime,
						Status:       models.FileStatusActive,
						LastSyncedAt: now,
					},
				}
				if err := tx.Create(&rec).Error; err != nil {
					return err
				}
				fileID = int64(rec.ID)
			} else {
				return result.Error
			}
		} else {
			updates := map[string]interface{}{
				"file_name":      info.Name(),
				"file_size":      fileSizeFromInfo(info),
				"is_dir":         info.IsDir(),
				"mod_time":       modTime,
				"status":         models.FileStatusActive,
				"last_synced_at": now,
				"updated_at":     now,
				"deleted_at":     nil,
				// full_path 同步刷新（/rootName/filePath），保持与 file_path 一致
				"full_path": "/" + rootName + dbPath,
			}
			if err := tx.Model(&record).Updates(updates).Error; err != nil {
				return err
			}
			fileID = int64(record.ID)
		}
		return nil
	})
	if err != nil {
		release()
		return err
	}

	// 收敛同路径重复行：历史上已产生的重复（或存在其他实例/写入方时）在同步后也只保留一条，
	// 并把 uploader_ip/哈希/备注等有效字段合并到保留行
	if keeperID, removed, cerr := collapsePublicRecordDuplicates(s.db, rootName, dbPath); cerr != nil {
		utils.Warn("索引同步后收敛重复记录失败",
			utils.String("root", rootName),
			utils.String("path", dbPath),
			utils.Err(cerr))
	} else {
		if removed > 0 {
			utils.Info("索引同步收敛重复记录",
				utils.String("root", rootName),
				utils.String("path", dbPath),
				utils.Int("removed", removed))
		}
		if keeperID > 0 {
			fileID = int64(keeperID)
		}
	}
	// 必须在此释放：IndexFile 内部会同步落盘（含 fsync），不能占着全局写锁
	release()

	// 索引同步（幂等，按 fileID 覆盖）；未注入 notifier 时无副作用
	if s.notifier != nil && fileID > 0 {
		if nerr := s.notifier.IndexFile(fileID, info.Name()); nerr != nil {
			utils.Warn("同步文件名检索索引失败",
				utils.Int64("id", fileID),
				utils.String("name", info.Name()),
				utils.Err(nerr))
		}
	}
	return nil
}

// RemoveFile 删除文件时软删除索引记录
// filePath: 相对于公开根目录的路径
func (s *Syncer) RemoveFile(rootName, filePath string) error {
	return s.withRetry(func() error {
		return s.removeFileOnce(rootName, filePath)
	})
}

// removeFileOnce 执行单次删除（不含重试）
func (s *Syncer) removeFileOnce(rootName, filePath string) error {
	dbPath := filepath.ToSlash(filePath)
	// 标准化 file_path：确保有前导 /
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	now := utils.Now()
	updates := map[string]interface{}{
		"status":     models.FileStatusDeleted,
		"updated_at": now,
	}

	// 收集被软删除记录的 ID，事务提交后同步删除检索索引条目
	var affectedIDs []int64

	// 与扫描/哈希/增量同步共用后台写锁，避免并发写库触发 database is locked
	release := lockWrite()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 如果是目录, 递归软删除其下所有文件
		isDir, err := s.isDirectory(rootName, dbPath)
		if err != nil {
			utils.Warn("检查目录状态失败, 按文件处理",
				utils.String("path", dbPath),
				utils.String("root", rootName),
				utils.Err(err))
		}

		var rows []models.FileRecordPublic
		if isDir {
			prefix := strings.TrimSuffix(dbPath, "/") + "/"
			if err := tx.Model(&models.FileRecordPublic{}).
				Where("root_name = ? AND (file_path = ? OR file_path LIKE ?) AND status = ?",
					rootName, dbPath, prefix+"%", models.FileStatusActive).
				Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) > 0 {
				ids := make([]uint, 0, len(rows))
				for _, r := range rows {
					ids = append(ids, r.ID)
				}
				if err := tx.Model(&models.FileRecordPublic{}).
					Where("id IN ?", ids).
					Updates(updates).Error; err != nil {
					return err
				}
			}
		} else {
			if err := tx.Model(&models.FileRecordPublic{}).
				Where("root_name = ? AND file_path = ? AND status = ?",
					rootName, dbPath, models.FileStatusActive).
				Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) > 0 {
				ids := make([]uint, 0, len(rows))
				for _, r := range rows {
					ids = append(ids, r.ID)
				}
				if err := tx.Model(&models.FileRecordPublic{}).
					Where("id IN ?", ids).
					Updates(updates).Error; err != nil {
					return err
				}
			}
		}

		for _, r := range rows {
			affectedIDs = append(affectedIDs, int64(r.ID))
		}
		return nil
	})
	if err != nil {
		release()
		return err
	}
	release()

	if s.notifier != nil {
		for _, id := range affectedIDs {
			if derr := s.notifier.Delete(id); derr != nil {
				utils.Warn("删除文件名检索索引失败",
					utils.Int64("id", id),
					utils.Err(derr))
			}
		}
	}
	return nil
}

// MoveFile 移动/重命名文件时更新索引
func (s *Syncer) MoveFile(rootName, oldPath, newPath string) error {
	return s.withRetry(func() error {
		return s.moveFileOnce(rootName, oldPath, newPath)
	})
}

// moveFileOnce 执行单次移动（不含重试）
func (s *Syncer) moveFileOnce(rootName, oldPath, newPath string) error {
	oldDbPath := filepath.ToSlash(oldPath)
	newDbPath := filepath.ToSlash(newPath)
	// 标准化 file_path：确保有前导 /
	if !strings.HasPrefix(oldDbPath, "/") {
		oldDbPath = "/" + oldDbPath
	}
	if !strings.HasPrefix(newDbPath, "/") {
		newDbPath = "/" + newDbPath
	}
	now := utils.Now()
	// 移动后同时恢复 status/deleted_at，覆盖 watcher 已先软删旧记录（"复活"）的情况；
	// 对原本 active 的记录无副作用。
	moveUpdates := map[string]interface{}{
		"file_name": filepath.Base(strings.TrimSuffix(newDbPath, "/")),
		"file_path": newDbPath,
		// full_path 同步更新：/rootName/newDbPath
		"full_path":      "/" + rootName + newDbPath,
		"status":         models.FileStatusActive,
		"deleted_at":     nil,
		"updated_at":     now,
		"last_synced_at": now,
	}

	var topID int64

	// 与扫描/哈希/增量同步共用后台写锁，避免并发写库触发 database is locked
	release := lockWrite()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 查找旧记录（优先 active）
		var record models.FileRecordPublic
		result := tx.Where("root_name = ? AND file_path = ? AND status = ?",
			rootName, oldDbPath, models.FileStatusActive).First(&record)
		if result.Error == gorm.ErrRecordNotFound {
			// 移动成功后，文件系统监听器可能已先处理 Remove 事件、把旧记录软删除，
			// 此时回退匹配已软删除的旧记录，在移动的同时将其复活，避免索引记录丢失或重建出新 ID。
			fallback := tx.Where("root_name = ? AND file_path = ? AND status = ?",
				rootName, oldDbPath, models.FileStatusDeleted).Order("id ASC").First(&record)
			if fallback.Error == gorm.ErrRecordNotFound {
				// 无任何旧记录（例如尚未建索引），按 SyncFile 逻辑在目标路径新建记录
				return s.createRecordAtPath(tx, rootName, newDbPath, now, &topID)
			}
			if fallback.Error != nil {
				return fallback.Error
			}
		} else if result.Error != nil {
			return result.Error
		}
		topID = int64(record.ID)

		if record.IsDir {
			prefix := strings.TrimSuffix(oldDbPath, "/") + "/"
			subExpr := gorm.Expr("REPLACE(file_path, ?, ?)", oldDbPath+"/", newDbPath+"/")
			// 子文件的 full_path 需要按新的 file_path 重新拼接 /rootName + ...
			// 使用 REPLACE 同时替换 file_path 和 full_path（full_path = /rootName + file_path）
			subFullPathExpr := gorm.Expr(
				"REPLACE(full_path, ?, ?)",
				"/"+rootName+oldDbPath+"/",
				"/"+rootName+newDbPath+"/",
			)

			// 更新目录自身
			if err := tx.Model(&models.FileRecordPublic{}).
				Where("id = ?", record.ID).
				Updates(moveUpdates).Error; err != nil {
				return err
			}
			// 更新子文件
			return tx.Model(&models.FileRecordPublic{}).
				Where("root_name = ? AND file_path LIKE ? AND status = ?",
					rootName, prefix+"%", models.FileStatusActive).
				Updates(map[string]interface{}{
					"file_path":      subExpr,
					"full_path":      subFullPathExpr,
					"updated_at":     now,
					"last_synced_at": now,
				}).Error
		}

		// 文件移动: 更新路径
		return tx.Model(&record).Updates(moveUpdates).Error
	})
	if err != nil {
		release()
		return err
	}
	release()

	// 移动/重命名后，按最新记录状态重入检索索引（以覆盖旧文件名为准）
	if s.notifier != nil && topID > 0 {
		var refreshed models.FileRecordPublic
		if rerr := s.db.Where("id = ?", topID).First(&refreshed).Error; rerr == nil {
			if ierr := s.notifier.IndexFile(topID, refreshed.FileName); ierr != nil {
				utils.Warn("同步移动后文件名检索索引失败",
					utils.Int64("id", topID),
					utils.Err(ierr))
			}
		}
	}
	return nil
}

// normalizeDBFilePath 标准化索引表中的 file_path：统一正斜杠并补前导 /。
func normalizeDBFilePath(filePath string) string {
	dbPath := filepath.ToSlash(filePath)
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	return dbPath
}

// ActiveRecordSet 批量判定一组路径中哪些已有 active 索引记录（重命名配对用）。
// 一次 IN 查询替代逐路径查询，避免解压/批量改名时的 N 次查库。
// 返回的 key 是规范化后的 file_path（带前导 /）；出错时返回已查到的部分。
func (s *Syncer) ActiveRecordSet(rootName string, filePaths []string) map[string]bool {
	result := make(map[string]bool, len(filePaths))
	if len(filePaths) == 0 {
		return result
	}

	// SQLite 等驱动对单条语句参数个数有上限，按小块分批查询
	const batchSize = 500
	for start := 0; start < len(filePaths); start += batchSize {
		end := start + batchSize
		if end > len(filePaths) {
			end = len(filePaths)
		}
		dbPaths := make([]string, 0, end-start)
		for _, p := range filePaths[start:end] {
			dbPaths = append(dbPaths, normalizeDBFilePath(p))
		}
		var rows []string
		if err := s.db.Model(&models.FileRecordPublic{}).
			Where("root_name = ? AND file_path IN ? AND status = ?", rootName, dbPaths, models.FileStatusActive).
			Pluck("file_path", &rows).Error; err != nil {
			utils.Warn("批量查询文件记录失败(重命名配对)",
				utils.String("root", rootName),
				utils.Int("count", len(dbPaths)),
				utils.Err(err))
			continue
		}
		for _, p := range rows {
			result[p] = true
		}
	}
	return result
}

// MarkHashPending 将指定记录的 hash 状态置回 pending，供"已写完文件又被追加/覆盖写"
// 时标记待重算使用；写入中的文件 hash 重新计算只能发生在它真正写完稳定之后。
// 仅对 active 记录生效，记录不存在或无变化时无副作用。
func (s *Syncer) MarkHashPending(rootName, filePath string) {
	dbPath := filepath.ToSlash(filePath)
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	release := lockWrite()
	defer release()
	if err := s.db.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND file_path = ? AND status = ?",
			rootName, dbPath, models.FileStatusActive).
		Update("hash_status", "pending").Error; err != nil {
		utils.Warn("标记 hash 待重算失败",
			utils.String("root", rootName),
			utils.String("path", dbPath),
			utils.Err(err))
	}
}

// createRecordAtPath 在目标路径新建一条 active 索引记录（moveFileOnce 的无旧记录兜底分支）。
// 仅在"完全无旧记录"的罕见分支执行一次 stat。
func (s *Syncer) createRecordAtPath(tx *gorm.DB, rootName, dbPath string, now time.Time, topID *int64) error {
	info, err := s.statEntry(rootName, dbPath)
	if err != nil {
		return fmt.Errorf("获取文件信息失败: %w", err)
	}
	rec := models.FileRecordPublic{
		FileRecordBase: models.FileRecordBase{
			FileName:     info.Name(),
			FilePath:     dbPath,
			RootName:     rootName,
			FullPath:     "/" + rootName + dbPath,
			FileSize:     fileSizeFromInfo(info),
			IsDir:        info.IsDir(),
			ModTime:      info.ModTime(),
			Status:       models.FileStatusActive,
			LastSyncedAt: now,
		},
	}
	if err := tx.Create(&rec).Error; err != nil {
		return err
	}
	if topID != nil {
		*topID = int64(rec.ID)
	}
	return nil
}

// withRetry 带指数退避的重试包装
func (s *Syncer) withRetry(fn func() error) error {
	var err error
	delays := []time.Duration{
		s.retryBase,
		s.retryBase * 5,
		s.retryBase * 30,
	}

	for i := 0; i <= s.maxRetry; i++ {
		if err = fn(); err == nil {
			return nil
		}
		utils.Warn("索引同步失败, 准备重试",
			utils.Int("attempt", i+1),
			utils.Int("max", s.maxRetry+1),
			utils.Err(err))

		if i < len(delays) {
			time.Sleep(delays[i])
		}
	}
	return fmt.Errorf("索引同步重试 %d 次后仍然失败: %w", s.maxRetry+1, err)
}

// isDirectory 检查 file_records_public 中是否为目录
func (s *Syncer) isDirectory(rootName, dbPath string) (bool, error) {
	var count int64
	err := s.db.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND file_path = ? AND is_dir = ? AND status = ?",
			rootName, dbPath, true, models.FileStatusActive).
		Count(&count).Error
	return count > 0, err
}
