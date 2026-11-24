package appmeta

import (
	"strings"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestGetSQLQuotesReservedKey 防止回归：key 是 MySQL 保留字，
// 条件必须交给 ORM 加引号，否则 MySQL 5 会报 1064 语法错误。
func TestGetSQLQuotesReservedKey(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN:                       "u:p@tcp(127.0.0.1:3306)/db",
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DryRun:               true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("打开 dry-run 数据库失败: %v", err)
	}

	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		var m AppMeta
		return tx.Where(map[string]interface{}{"key": "indexes.file_records"}).Take(&m)
	})
	if !strings.Contains(sql, "`key`") {
		t.Fatalf("key 未被方言加引号: %s", sql)
	}
}
