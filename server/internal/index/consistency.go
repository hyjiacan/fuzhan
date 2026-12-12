package index

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/storage"
	"fuzhan/internal/utils"
	"gorm.io/gorm"
)

// consistencyFixBatchSize 属性修复的单批条目上限：
// 每批合并为一条 CASE WHEN UPDATE，避免每个变更文件各产生一次 autocommit。
const consistencyFixBatchSize = 200

// consistencyRecord 一致性校验所需的精简记录投影。
// 刻意不加载 notes(4096) / uploader_ip / hash_status 等与比对无关的大字段，
// 使百万级根目录的常驻内存从「记录数 × 整行」降到「记录数 × 数十字节」。
type consistencyRecord struct {
	ID       uint
	FileName string
	FilePath string
	FileSize int64
	ModTime  time.Time
	Xxh3Hash string
}

// mismatchFix 一条待修复的属性差异（按主键回填，避免再按路径匹配）。
type mismatchFix struct {
	id      uint
	size    int64
	modTime time.Time
}

// ConsistencyChecker 一致性校验器
// 定期比较 FileRecord 索引与文件系统的实际状态,
// 发现不一致时自动修复并记录报告。
type ConsistencyChecker struct {
	db        *gorm.DB
	rootNames map[string]string
	storages  map[string]storage.Storage // rootName → Storage（远端后端注入）
}

// NewConsistencyChecker 创建一致性校验器
func NewConsistencyChecker(db *gorm.DB, rootNames map[string]string) *ConsistencyChecker {
	return &ConsistencyChecker{
		db:        db,
		rootNames: rootNames,
	}
}

// SetStorages 注入公开多根目录的存储后端映射（rootName → Storage）。
func (c *ConsistencyChecker) SetStorages(storages map[string]storage.Storage) {
	c.storages = storages
}

// storageFor 返回指定根目录的存储后端。远端后端（非 local）时 remote=true，
// 校验将通过 Storage 接口遍历；本地后端（含未注入）保持 rootNames 物理路径语义。
// 与 Scanner.storageFor 语义一致。
func (c *ConsistencyChecker) storageFor(rootName string) (storage.Storage, bool) {
	st, ok := c.storages[rootName]
	if !ok || st == nil || st.Kind() == "local" {
		return nil, false
	}
	return st, true
}

// RunCheck 执行一次一致性校验
func (c *ConsistencyChecker) RunCheck(ctx context.Context) (*ConsistencyReport, error) {
	startTime := utils.Now()
	utils.Info("一致性校验开始")

	report := &ConsistencyReport{
		CheckedAt: startTime,
	}

	// 按根目录名称排序保证顺序
	names := make([]string, 0, len(c.rootNames))
	for name := range c.rootNames {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, rootName := range names {
		rootPath := c.rootNames[rootName]

		select {
		case <-ctx.Done():
			return report, ctx.Err()
		default:
		}

		if err := c.checkRootDir(ctx, rootName, rootPath, report); err != nil {
			utils.Error("根目录一致性校验失败",
				utils.String("root_name", rootName),
				utils.Err(err))
		}
	}

	// 兜底：收敛历史遗留或异常并发产生的同一路径重复记录（幂等，无重复时不写库）
	DedupePublicFileRecords(c.db)

	report.Duration = time.Since(startTime)
	utils.Info("一致性校验完成",
		utils.Int("missing_in_fs", len(report.MissingInFS)),
		utils.Int("missing_in_db", len(report.MissingInDB)),
		utils.Int("mismatched", len(report.Mismatched)),
		utils.Int("auto_fixed", report.AutoFixed),
		utils.Duration("duration", report.Duration))

	return report, nil
}

// checkRootDir 检查单个根目录的一致性
func (c *ConsistencyChecker) checkRootDir(ctx context.Context, rootName, rootPath string, report *ConsistencyReport) error {
	st, remote := c.storageFor(rootName)
	if !remote {
		// 护栏：根不可遍历（junction/符号链接/挂载不可用）时跳过, 否则会把
		// 有效索引经 fixMissingInFS 批量标记为 deleted（数据丢失）。
		// 远端后端根为虚拟前缀（无真实磁盘路径），跳过 Lstat 护栏。
		if ok, reason := validateScanRoot(rootPath); !ok {
			utils.Warn("一致性校验跳过根目录: 根不可遍历",
				utils.String("root_name", rootName),
				utils.String("root_path", rootPath),
				utils.String("reason", reason))
			return nil
		}
	}

	// 1. 加载所有活跃记录的必要列作为差集基准。
	// 只取 id/file_name/file_path/file_size/mod_time/xxh3_hash 并逐行流式扫描，跳过 notes(4096) 等大字段：
	// 百万级根目录下常驻内存从「记录数 × 整行」降到「记录数 × 数十字节」，且不产生整表切片。
	// 差集语义保持不变（仍以完整 path→记录 映射为基准），避免退化成仅 ID 集合后无法判断「DB 多余」。
	dbMap := make(map[string]consistencyRecord)
	rows, err := c.db.Model(&models.FileRecordPublic{}).
		Select("id, file_name, file_path, file_size, mod_time, xxh3_hash").
		Where("root_name = ? AND status = ?", rootName, models.FileStatusActive).
		Rows()
	if err != nil {
		return err
	}
	var dbRowCount int64
	for rows.Next() {
		var r consistencyRecord
		if scanErr := rows.Scan(&r.ID, &r.FileName, &r.FilePath, &r.FileSize, &r.ModTime, &r.Xxh3Hash); scanErr != nil {
			rows.Close()
			return scanErr
		}
		dbMap[r.FilePath] = r
		dbRowCount++
	}
	scanErr := rows.Err()
	rows.Close()
	if scanErr != nil {
		return scanErr
	}
	// 与改动前一致：TotalDB 统计索引行数（含同路径重复行），而非去重后的路径数。
	report.TotalDB += dbRowCount

	now := utils.Now()
	// 文件系统存在但索引缺失的记录 → 收集后批量新增，避免大目录首次校验时逐条写库
	var pendingCreate []models.FileRecordPublic
	lastCreateFlush := time.Now()
	// flushPendingCreate 批量新增已收集的缺失记录；满批或达到时间兜底间隔即触发
	flushPendingCreate := func() {
		if len(pendingCreate) == 0 {
			return
		}
		release := lockWrite()
		err := c.db.CreateInBatches(pendingCreate, 200).Error
		release()
		if err != nil {
			utils.Error("自动修复批量新增索引记录失败",
				utils.String("root", rootName),
				utils.Int("count", len(pendingCreate)),
				utils.Err(err))
		}
		pendingCreate = pendingCreate[:0]
		lastCreateFlush = time.Now()
	}
	// 索引存在但文件系统已删除的记录 ID → 收集后批量标记删除
	var missingInFSIDs []uint

	// 属性不匹配的待修复项 → 每 200 条合并为单条 CASE WHEN 更新，
	// 避免大目录校验时每个变更文件各产生一次 autocommit。
	var pendingFix []mismatchFix
	lastFixFlush := time.Now()
	flushPendingFix := func() {
		if len(pendingFix) == 0 {
			return
		}
		ids := make([]uint, 0, len(pendingFix))
		var sizeCase, modCase strings.Builder
		sizeCase.WriteString("CASE id")
		modCase.WriteString("CASE id")
		sizeArgs := make([]interface{}, 0, len(pendingFix)*2)
		modArgs := make([]interface{}, 0, len(pendingFix)*2)
		for _, f := range pendingFix {
			ids = append(ids, f.id)
			sizeCase.WriteString(" WHEN ? THEN ?")
			sizeArgs = append(sizeArgs, f.id, f.size)
			modCase.WriteString(" WHEN ? THEN ?")
			modArgs = append(modArgs, f.id, f.modTime)
		}
		sizeCase.WriteString(" END")
		modCase.WriteString(" END")

		now := utils.Now()
		release := lockWrite()
		err := c.db.Model(&models.FileRecordPublic{}).
			Where("id IN ?", ids).
			Updates(map[string]interface{}{
				"file_size":      gorm.Expr(sizeCase.String(), sizeArgs...),
				"mod_time":       gorm.Expr(modCase.String(), modArgs...),
				"last_synced_at": now,
				"updated_at":     now,
			}).Error
		release()
		if err != nil {
			utils.Error("自动修复批量更新记录失败",
				utils.String("root", rootName),
				utils.Int("count", len(pendingFix)),
				utils.Err(err))
		}
		pendingFix = pendingFix[:0]
		lastFixFlush = time.Now()
	}

	// 2. 遍历文件系统
	fsSeen := make(map[string]bool)

	// handleEntry 处理一个遍历到的目录/文件项：对比 DB 记录、收集差异或修复。
	// 本地（filepath.Walk）与远端（walkStorage）两条遍历路径共用此处理逻辑。
	handleEntry := func(relPath string, info os.FileInfo) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		fsSeen[relPath] = true
		report.TotalFS++

		dbRec, exists := dbMap[relPath]
		if !exists {
			// 文件在文件系统上但不在 DB 中 -> 新增
			report.MissingInDB = append(report.MissingInDB, ConsistencyDiff{
				RootName:    rootName,
				FilePath:    relPath,
				FullPath:    "/" + rootName + relPath,
				FileName:    info.Name(),
				Description: "文件系统存在但索引缺失",
			})
			pendingCreate = append(pendingCreate, models.FileRecordPublic{
				FileRecordBase: models.FileRecordBase{
					FileName:     info.Name(),
					FilePath:     relPath,
					RootName:     rootName,
					FullPath:     "/" + rootName + relPath,
					FileSize:     fileSizeFromInfo(info),
					IsDir:        info.IsDir(),
					ModTime:      info.ModTime(),
					Status:       models.FileStatusActive,
					LastSyncedAt: now,
				},
			})
			report.AutoFixed++
			// 满批或达到时间兜底间隔即落库，避免大目录遍历期间记录只存在内存
			if len(pendingCreate) >= 200 || time.Since(lastCreateFlush) >= scanBatchFlushInterval {
				flushPendingCreate()
			}
			return nil
		}

		// 文件同时在文件系统和 DB 中 -> 检查属性
		delete(dbMap, relPath) // 从 dbMap 移除, 剩下的就是 DB 多余

		if info.IsDir() || info.Size() == 0 {
			return nil // 不检查目录和空文件的哈希
		}

		// 检查大小和修改时间是否变化
		var fileSize int64
		if !info.IsDir() {
			fileSize = info.Size()
		}
		modTimeChanged := !dbRec.ModTime.Equal(info.ModTime())
		sizeChanged := dbRec.FileSize != fileSize

		if modTimeChanged || sizeChanged {
			report.Mismatched = append(report.Mismatched, ConsistencyDiff{
				RootName:    rootName,
				FilePath:    relPath,
				FullPath:    "/" + rootName + relPath,
				FileName:    info.Name(),
				Description: "文件属性变更（大小或修改时间）",
			})
			pendingFix = append(pendingFix, mismatchFix{id: dbRec.ID, size: fileSize, modTime: info.ModTime()})
			report.AutoFixed++
			if len(pendingFix) >= consistencyFixBatchSize || time.Since(lastFixFlush) >= scanBatchFlushInterval {
				flushPendingFix()
			}
			return nil
		}

		// 检查哈希是否为空
		if dbRec.Xxh3Hash == "" && !info.IsDir() {
			report.Mismatched = append(report.Mismatched, ConsistencyDiff{
				RootName:    rootName,
				FilePath:    relPath,
				FullPath:    "/" + rootName + relPath,
				FileName:    info.Name(),
				Description: "哈希值缺失",
			})
			pendingFix = append(pendingFix, mismatchFix{id: dbRec.ID, size: fileSize, modTime: info.ModTime()})
			report.AutoFixed++
			if len(pendingFix) >= consistencyFixBatchSize || time.Since(lastFixFlush) >= scanBatchFlushInterval {
				flushPendingFix()
			}
		}

		return nil
	}

	var walkErr error
	if remote {
		// 远端后端：无真实磁盘，用 Storage.List 递归遍历（替代 filepath.Walk）。
		entryCh := make(chan walkEntry, 256)
		walkDone := make(chan error, 1)
		go func() {
			walkDone <- walkStorage(ctx, st, "/", entryCh)
		}()
		for e := range entryCh {
			herr := handleEntry(e.relPath, e.info)
			if herr != nil {
				walkErr = herr
				// 取消后 walkStorage 会关闭 entryCh, 消费端退出
			}
		}
		if werr := <-walkDone; walkErr == nil {
			walkErr = werr
		}
	} else {
		walkErr = filepath.Walk(rootPath, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				utils.Warn("校验跳过无法访问的文件", utils.String("path", path), utils.Err(err))
				return nil
			}
			relPath, relErr := filepath.Rel(rootPath, path)
			if relErr != nil || relPath == "." {
				return nil
			}
			relPath = filepath.ToSlash(relPath)
			// 标准化 file_path：确保有前导 /，FullPath 格式：/rootName/path
			if !strings.HasPrefix(relPath, "/") {
				relPath = "/" + relPath
			}
			return handleEntry(relPath, info)
		})
	}

	// 3. 批量新增文件系统存在但索引缺失的记录
	flushPendingCreate()
	// 3.1 批量落库属性修复（剩余的未满批项）
	flushPendingFix()

	// 4. 处理 DB 中有但文件系统上不存在的记录
	for path, rec := range dbMap {
		report.MissingInFS = append(report.MissingInFS, ConsistencyDiff{
			RootName:    rootName,
			FilePath:    path,
			FullPath:    "/" + rootName + path,
			FileName:    rec.FileName,
			Description: "索引存在但文件系统已删除",
		})
		missingInFSIDs = append(missingInFSIDs, rec.ID)
		report.AutoFixed++
	}

	// 5. 批量标记索引存在但文件系统已删除的记录
	if len(missingInFSIDs) > 0 {
		release := lockWrite()
		if err := c.db.Model(&models.FileRecordPublic{}).
			Where("id IN ?", missingInFSIDs).
			Updates(map[string]interface{}{
				"status":     models.FileStatusDeleted,
				"updated_at": now,
			}).Error; err != nil {
			utils.Error("自动修复批量标记删除失败",
				utils.String("root", rootName),
				utils.Int("count", len(missingInFSIDs)),
				utils.Err(err))
		}
		release()
	}

	return walkErr
}
