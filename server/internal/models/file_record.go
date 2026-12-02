package models

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
)

// 索引保障任务的 appmeta 键与版本 token。
// 索引保障逻辑是幂等的，但每次启动都会对每张表 × 每个索引做 HasIndex 元数据查询，
// 因此用 appmeta 记录完成标记：token 未变则整体跳过。
// 修改对应索引定义（增删索引、改列、改唯一性）时必须递增对应 token，否则存量库不会重新执行。
const (
	indexMetaKeyFileRecords      = "indexes.file_records"
	indexMetaKeyOperationRecords = "indexes.operation_records"
	indexMetaKeyOperationCleanup = "indexes.operation_records.cleanup"
	indexMetaKeySecurityEvents   = "indexes.security_events"
	// v2：MySQL 下超长字符串列改用前缀索引（见 createIndexIfMissing），需对存量库重新执行一次
	indexMetaTokenIndexesV2 = "v2"
	// v3：operation_records 新增访问统计覆盖索引 (created_at,user_id) / (created_at,client_ip)
	indexMetaTokenIndexesV3 = "v3"
	// v4：operation_records 新增关键词聚合索引 (action,search_word,created_at)
	indexMetaTokenIndexesV4 = "v4"
	// v5：file_records 新增热门下载索引 (status,is_dir,download_count)
	indexMetaTokenIndexesV5 = "v5"
	// v6：file_records_public 新增哈希映射水位索引 (root_name,status,last_synced_at)
	indexMetaTokenIndexesV6 = "v6"
	// v7：file_records_public 新增 web 渠道下载计数列 download_count_web 及其热门索引
	indexMetaTokenIndexesV7 = "v7"
	// v8：api_key_call_logs / security_events 新增重复合并键唯一索引 dedup_key
	indexMetaTokenIndexesV8 = "v8"
)

// FileStatus 文件状态
type FileStatus string

const (
	// FileStatusActive 文件正常
	FileStatusActive FileStatus = "active"
	// FileStatusDeleted 文件已删除（软删除）
	FileStatusDeleted FileStatus = "deleted"
)

// FileRecordBase 文件索引记录基础结构
// 三张索引表共用此结构体，通过不同的 TableName 区分
// 索引由 EnsureFileRecordIndexes 函数统一创建，命名格式为 idx__{table}__{col1}_{col2}_...
// FullPath 字段同步存储 rootName/filePath，避免运行时拼接
type FileRecordBase struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	FileName      string    `gorm:"size:512;not null" json:"file_name"`
	FilePath      string    `gorm:"size:1024;not null" json:"file_path"`
	RootName      string    `gorm:"size:128;not null" json:"root_name"`
	FullPath      string    `gorm:"size:1024;not null" json:"full_path"` // /rootName/filePath 完整路径（带前导 /）
	FileSize      int64     `gorm:"not null" json:"file_size"`
	IsDir         bool      `gorm:"not null;default:false" json:"is_dir"`
	Xxh3Hash      string    `gorm:"size:64" json:"xxh3_hash"`
	HashStatus    string    `gorm:"size:20;default:pending" json:"hash_status"` // pending/done/failed
	HashError     string    `gorm:"size:512" json:"hash_error"`                 // 失败原因
	HashRetries   int       `gorm:"default:0" json:"hash_retries"`              // 已重试次数
	ModTime       time.Time `gorm:"not null" json:"modified_time"`
	Notes         string    `gorm:"size:4096" json:"notes"`
	DownloadCount int64     `gorm:"not null;default:0" json:"download_count"` // 公共文件下载次数
	// DownloadCountWeb 公共文件经 web 渠道的下载次数：Web 端「热门下载」榜单只统计该列，
	// 使 FTP/WebDAV/OpenAPI 等其它渠道的下载不影响面向 Web 用户的榜单。
	// 与 download_count 同源写入（同一「新下载请求」判定），仅 web 渠道在其上额外累加。
	DownloadCountWeb int64          `gorm:"not null;default:0" json:"download_count_web"`
	UploaderIP       string         `gorm:"size:45" json:"uploader_ip,omitempty"` // 上传者IP（公开文件），用于"IP一致允许覆盖/重命名/删除"
	Status           FileStatus     `gorm:"size:20;default:active" json:"status"`
	OwnerID          string         `gorm:"size:64" json:"owner_id"` // 所有者标识：public 为空，temp 为 IP，private 为用户 ID
	LastSyncedAt     time.Time      `gorm:"not null" json:"last_synced_at"`
	CreatedAt        time.Time      `gorm:"not null" json:"created_at"`
	UpdatedAt        time.Time      `gorm:"not null" json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"deleted_at"`
}

// FileRecordPublic 公开文件索引表
type FileRecordPublic struct {
	FileRecordBase
}

func (FileRecordPublic) TableName() string {
	return "file_records_public"
}

// FileRecordTemp 临时文件索引表
type FileRecordTemp struct {
	FileRecordBase
}

func (FileRecordTemp) TableName() string {
	return "file_records_temp"
}

// FileRecordPrivate 私有文件索引表
// ShareCode 承载分享码（128bit hex 32字符），仅作分享/下载凭证、与存储布局解耦；
// FilePath 为私有存储内的真实相对路径（含子目录+真实文件名）。
type FileRecordPrivate struct {
	FileRecordBase
	ShareCode string `gorm:"size:64" json:"share_code,omitempty"`
}

func (FileRecordPrivate) TableName() string {
	return "file_records_private"
}

// createIndexIfMissing 幂等创建索引，兼容 SQLite / MySQL / PostgreSQL。
//
// 幂等判定交给 GORM Migrator.HasIndex（各驱动按自身方言实现，天然跨库）；
// 索引名/表名/列名以 Dialector.QuoteTo 交给方言引用，既避免反引号在
// PostgreSQL 报错，也避免 read 等保留字在 MySQL 未加引号报错。
//
// MySQL 长列前缀索引：InnoDB 单键上限 3072 字节（utf8mb4 每字符 4 字节），
// file_path / full_path 这类 varchar(1024) 直接建索引会以 1071 失败，
// 而本函数只记录警告，索引会静默缺失。故 MySQL 下索引总字节超限时，
// 对超过 191 字符的字符串列使用 191 字符前缀（764 字节）；前缀索引仍可用于
// 等值/范围查找，只是回表后再比较完整值。
//
// 不使用 Migrator.CreateIndex：索引名按表动态生成（三张索引表共用 FileRecordBase，
// 无法用结构体 tag 表达），而 CreateIndex 要求索引已在模型 schema 中声明。
func createIndexIfMissing(db *gorm.DB, model interface{}, name string, unique bool, columns ...string) {
	if db == nil || db.Migrator().HasIndex(model, name) {
		return
	}

	sql, err := buildCreateIndexSQL(db, model, name, unique, columns...)
	if err != nil {
		db.Logger.Warn(nil, "创建索引失败: %v, index: %s", err, name)
		return
	}
	if err := db.Exec(sql).Error; err != nil {
		// 索引创建失败不阻断启动（仅提示）
		db.Logger.Warn(nil, "创建索引失败: %v, SQL: %s", err, sql)
	}
}

// buildCreateIndexSQL 生成跨库 CREATE INDEX 语句。
// 标识符经 Dialector.QuoteTo 按方言引用；MySQL 下按 3072 字节键长上限
// 对超长字符串列追加 191 字符前缀，避免 CREATE INDEX 报 1071。
func buildCreateIndexSQL(db *gorm.DB, model interface{}, name string, unique bool, columns ...string) (string, error) {
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(model); err != nil || stmt.Table == "" {
		return "", fmt.Errorf("无法解析模型表名: %w", err)
	}

	// MySQL/InnoDB 单键最大 3072 字节；超过则对超长字符串列加前缀长度
	const mysqlMaxIndexKeyBytes = 3072
	prefixes := make([]int, len(columns))
	if db.Dialector.Name() == "mysql" {
		total := 0
		for _, col := range columns {
			total += indexColumnKeyBytes(stmt, col)
		}
		if total > mysqlMaxIndexKeyBytes {
			for i, col := range columns {
				if f := stmt.Schema.LookUpField(col); f != nil && f.DataType == "string" && f.Size > 191 {
					prefixes[i] = 191
				}
			}
		}
	}

	var sb strings.Builder
	if unique {
		sb.WriteString("CREATE UNIQUE INDEX ")
	} else {
		sb.WriteString("CREATE INDEX ")
	}
	db.Dialector.QuoteTo(&sb, name)
	sb.WriteString(" ON ")
	db.Dialector.QuoteTo(&sb, stmt.Table)
	sb.WriteString(" (")
	for i, col := range columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		db.Dialector.QuoteTo(&sb, col)
		if prefixes[i] > 0 {
			sb.WriteString("(" + strconv.Itoa(prefixes[i]) + ")")
		}
	}
	sb.WriteString(")")
	return sb.String(), nil
}

// indexColumnKeyBytes 估算某列在 MySQL 索引中占用的字节数。
// 字符串列按 utf8mb4（每字符 4 字节）与声明长度计算；其它类型按 8 字节估算。
func indexColumnKeyBytes(stmt *gorm.Statement, col string) int {
	if stmt.Schema == nil {
		return 8
	}
	f := stmt.Schema.LookUpField(col)
	if f == nil || f.DataType != "string" {
		return 8
	}
	size := f.Size
	if size <= 0 {
		size = 255
	}
	return size * 4
}

// fileRecordIndexTables 三张索引表（模型 + 表名）。
// 三表共用 FileRecordBase，索引名需按表区分，故不能用结构体 tag 声明。
var fileRecordIndexTables = []struct {
	model interface{}
	name  string
}{
	{model: &FileRecordPublic{}, name: FileRecordPublic{}.TableName()},
	{model: &FileRecordTemp{}, name: FileRecordTemp{}.TableName()},
	{model: &FileRecordPrivate{}, name: FileRecordPrivate{}.TableName()},
}

// EnsureFileRecordIndexes 为三张索引表创建索引
// 索引命名格式：idx__{table}__{col1}_{col2}_...
// 在 AutoMigrate 后调用，与 GORM 的自动索引创建解耦，避免 SQLite 索引名冲突。
// 通过 appmeta 版本门控：索引定义未变化（token 一致）时整体跳过；
// 修改索引定义时必须递增对应的版本号（当前为 indexMetaTokenIndexesV7）。
func EnsureFileRecordIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyFileRecords, indexMetaTokenIndexesV7, func() error {
		// 单列索引
		singleColIndexes := []string{
			"full_path",
			"xxh3_hash",
			"hash_status",
			"status",
			"owner_id",
			"last_synced_at",
			"deleted_at",
		}

		// 复合索引
		compositeIndexes := []struct {
			name    string
			columns []string
		}{
			{name: "root_name_file_path", columns: []string{"root_name", "file_path"}},
			{name: "root_name_status", columns: []string{"root_name", "status"}},
			{name: "hash_status_status", columns: []string{"hash_status", "status"}},
			{name: "owner_id_status_deleted_at", columns: []string{"owner_id", "status", "deleted_at"}},
			// 支持按根目录+完整路径快速关联（ResolvePublicFileID 及历史记录路径回查）
			{name: "root_name_full_path", columns: []string{"root_name", "full_path"}},
			// 支持重复文件分组（xxh3_hash 全量排序前先按 status 过滤）
			{name: "status_xxh3_hash", columns: []string{"status", "xxh3_hash"}},
		}

		for _, t := range fileRecordIndexTables {
			for _, col := range singleColIndexes {
				createIndexIfMissing(db, t.model, "idx__"+t.name+"__"+col, false, col)
			}
			for _, idx := range compositeIndexes {
				createIndexIfMissing(db, t.model, "idx__"+t.name+"__"+idx.name, false, idx.columns...)
			}
		}

		// 私有表额外建 share_code 唯一索引（分享下载按码直接反查）。
		// 空的 share_code（存量未迁移记录）在 SQLite 唯一索引下按 NULL 处理，多行互不冲突。
		createIndexIfMissing(db, &FileRecordPrivate{}, "idx__"+FileRecordPrivate{}.TableName()+"__share_code", true, "share_code")

		// 热门下载：公共表按「活跃 + 非目录 + 下载次数降序」取 Top-N。
		// 等值列在前、排序列在后，可直接命中索引取前 N 行，避免全表扫描与 filesort。
		publicName := FileRecordPublic{}.TableName()
		createIndexIfMissing(db, &FileRecordPublic{},
			"idx__"+publicName+"__status_is_dir_download_count", false,
			"status", "is_dir", "download_count")

		// Web 端热门下载榜单（仅 web 渠道口径），与上一条索引同构。
		createIndexIfMissing(db, &FileRecordPublic{},
			"idx__"+publicName+"__status_is_dir_download_count_web", false,
			"status", "is_dir", "download_count_web")

		// CLI 哈希映射缓存的水位：按根目录取 MAX(last_synced_at)，等值列在前可走索引右端直接取值。
		createIndexIfMissing(db, &FileRecordPublic{},
			"idx__"+publicName+"__root_name_status_last_synced_at", false,
			"root_name", "status", "last_synced_at")

		// 同一路径只允许一条 active 记录：并发"先查再建"的数据库级兜底。
		// 条件用 status='active' 而不是 deleted_at IS NULL：历史状态为 deleted 的行（deleted_at 为空）
		// 仍要保留给"删除记录"页面展示，不能参与冲突，否则文件恢复后再建索引会插入失败。
		// SQLite/PostgreSQL 支持部分唯一索引；MySQL 无部分索引，退化为应用层
		// lockWrite 串行化 + 写后收敛（collapsePublicRecordDuplicates）。
		if db != nil {
			if name := db.Dialector.Name(); name == "sqlite" || name == "postgres" {
				idx := "idx__" + FileRecordPublic{}.TableName() + "__active_path"
				if !db.Migrator().HasIndex(&FileRecordPublic{}, idx) {
					stmt := "CREATE UNIQUE INDEX IF NOT EXISTS " + idx +
						" ON " + FileRecordPublic{}.TableName() +
						" (root_name, file_path) WHERE status = '" + string(FileStatusActive) + "'"
					if err := db.Exec(stmt).Error; err != nil {
						// 存量仍有重复时建索引会失败；启动时的去重会先清掉，下次启动自动补建
						db.Logger.Warn(nil, "创建活跃路径唯一索引失败（存量存在重复记录时去重后再重试）: %v", err)
					}
				}
			}
		}
		return nil
	})
}

// EnsureOperationRecordIndexes 为操作记录表创建组合索引（单列索引由 GORM 自动迁移创建）。
// 最近/热门列表与统计都按 action + created_at 过滤排序，组合索引优于单列索引。
// 通过 appmeta 版本门控：索引定义未变化时整体跳过；修改索引定义时必须递增版本号。
func EnsureOperationRecordIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyOperationRecords, indexMetaTokenIndexesV4, func() error {
		compositeIndexes := []struct {
			name    string
			columns []string
		}{
			{name: "action_created_at", columns: []string{"action", "created_at"}},
			// 行为分析：按 dl_event 等值 + created_at 区间过滤，dl_ok 作覆盖列做成功/失败分支，
			// 使 summary/trend/heatmap/top-files/sources/aggregate 等均命中该覆盖索引。
			{name: "dl_event_created_at_dl_ok", columns: []string{"dl_event", "created_at", "dl_ok"}},
			// 分析缓存水位：判定「自某水位以来是否新增公开下载事件/inline 取最大 id」，用 (dl_event, id) 快速命中。
			{name: "dl_event_id", columns: []string{"dl_event", "id"}},
			// 下载次数重算：按 dl_counted 等值 + full_path 计数（删除记录后回退下载次数），
			// 同时覆盖「按 dl_counted 分组统计各路径计数」的全量对齐扫描，避免扫全表。
			{name: "dl_counted_full_path", columns: []string{"dl_counted", "full_path"}},
			// 访问统计：(created_at, user_id)/(created_at, client_ip) 覆盖「近 7 天活跃用户」
			// 与「近 5 分钟在线 IP」的 COUNT(DISTINCT)，时间窗内索引区间扫描且无需回表。
			{name: "created_at_user_id", columns: []string{"created_at", "user_id"}},
			{name: "created_at_client_ip", columns: []string{"created_at", "client_ip"}},
			// 热门关键词：action 等值 + created_at 时间窗 + 按 search_word 分组，
			// 用物化的小写列替代 GROUP BY LOWER(search_query)，使聚合在索引上完成。
			{name: "action_search_word_created_at", columns: []string{"action", "search_word", "created_at"}},
		}
		for _, idx := range compositeIndexes {
			createIndexIfMissing(db, &OperationRecord{}, "idx__operation_records__"+idx.name, false, idx.columns...)
		}
		return nil
	})
}

// CleanupOperationRecordIndexes 幂等清理 operation_records 上的历史冗余索引。
// 目标：删除 migrations/005 遗留的 idx_operation_records_action_created，其列与 Ensure 新建的
// idx__operation_records__action_created_at 完全一致（action, created_at），导致每次 INSERT 维护两棵
// 相同 B-tree（写放大）。删除对象被保留索引完全覆盖，零查询退化；仅存在于手动执行过 005.sql 的存量库。
// 用 GORM Migrator 做 HasIndex 探测 + DropIndex，规避 MySQL 不支持 DROP INDEX IF EXISTS 的方言差异，
// 跨库幂等；必须先于本函数调用 EnsureOperationRecordIndexes（确保保留索引已建好）。
// 通过 appmeta 版本门控：清理完成后不再重复探测；修改清理目标时必须递增版本号。
func CleanupOperationRecordIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyOperationCleanup, indexMetaTokenIndexesV2, func() error {
		if db == nil {
			return nil
		}
		dup := "idx_operation_records_action_created"
		if !db.Migrator().HasIndex(&OperationRecord{}, dup) {
			return nil
		}
		if err := db.Migrator().DropIndex(&OperationRecord{}, dup); err != nil {
			db.Logger.Warn(nil, "清理 operation_records 冗余索引失败: %v, index: %s", err, dup)
			return err
		}
		db.Logger.Info(nil, "已清理 operation_records 冗余索引 %s", dup)
		return nil
	})
}
