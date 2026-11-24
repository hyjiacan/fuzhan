package models

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 测试用的 dry-run 连接：不建立真实连接，仅用于生成各方言 SQL。
func dryRunDB(t *testing.T, dialector gorm.Dialector) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(dialector, &gorm.Config{
		DryRun:               true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("打开 dry-run 数据库失败: %v", err)
	}
	return db
}

// TestBuildCreateIndexSQL 校验索引 DDL 的跨库生成：
// 标识符按方言引用，MySQL 超长字符串列追加 191 字符前缀以规避 1071 键长超限。
func TestBuildCreateIndexSQL(t *testing.T) {
	mysqlDB := dryRunDB(t, mysql.New(mysql.Config{
		DSN:                       "u:p@tcp(127.0.0.1:3306)/db",
		SkipInitializeWithVersion: true,
	}))
	postgresDB := dryRunDB(t, postgres.New(postgres.Config{
		DSN: "postgres://u:p@127.0.0.1:5432/db",
	}))
	sqliteDB := dryRunDB(t, sqlite.Open("file::memory:?cache=shared"))

	cases := []struct {
		name    string
		db      *gorm.DB
		model   interface{}
		index   string
		unique  bool
		columns []string
		want    string
	}{
		{
			name:    "mysql 单列超长路径加前缀",
			db:      mysqlDB,
			model:   &FileRecordPublic{},
			index:   "idx__file_records_public__full_path",
			columns: []string{"full_path"},
			want:    "CREATE INDEX `idx__file_records_public__full_path` ON `file_records_public` (`full_path`(191))",
		},
		{
			name:    "mysql 复合长路径加前缀",
			db:      mysqlDB,
			model:   &FileRecordPublic{},
			index:   "idx__file_records_public__root_name_file_path",
			columns: []string{"root_name", "file_path"},
			want:    "CREATE INDEX `idx__file_records_public__root_name_file_path` ON `file_records_public` (`root_name`, `file_path`(191))",
		},
		{
			name:    "mysql 短列不加前缀",
			db:      mysqlDB,
			model:   &OperationRecord{},
			index:   "idx__operation_records__action_created_at",
			columns: []string{"action", "created_at"},
			want:    "CREATE INDEX `idx__operation_records__action_created_at` ON `operation_records` (`action`, `created_at`)",
		},
		{
			name:    "postgres 不生成前缀",
			db:      postgresDB,
			model:   &FileRecordPublic{},
			index:   "idx__file_records_public__full_path",
			columns: []string{"full_path"},
			want:    `CREATE INDEX "idx__file_records_public__full_path" ON "file_records_public" ("full_path")`,
		},
		{
			name:    "sqlite 不生成前缀",
			db:      sqliteDB,
			model:   &FileRecordPrivate{},
			index:   "idx__file_records_private__share_code",
			unique:  true,
			columns: []string{"share_code"},
			// glebarez/sqlite 驱动统一用反引号引用标识符（SQLite 兼容）
			want: "CREATE UNIQUE INDEX `idx__file_records_private__share_code` ON `file_records_private` (`share_code`)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildCreateIndexSQL(tc.db, tc.model, tc.index, tc.unique, tc.columns...)
			if err != nil {
				t.Fatalf("生成索引 DDL 失败: %v", err)
			}
			if got != tc.want {
				t.Errorf("DDL 不符\n got: %s\nwant: %s", got, tc.want)
			}
		})
	}
}
