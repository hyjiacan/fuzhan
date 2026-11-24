package behavioranalytics

import "gorm.io/gorm"

// 行为分析的聚合尽量下推到 SQL，避免把区间内全部下载记录读入 Go 内存。
// 项目时间统一按 UTC 存储，但各数据库的日期函数不同，这里集中适配三种方言。

// dateKeyExpr 返回把时间列格式化为 'YYYY-MM-DD'（UTC）的 SQL 表达式。
func dateKeyExpr(db *gorm.DB, col string) string {
	switch db.Dialector.Name() {
	case "sqlite":
		return "strftime('%Y-%m-%d', " + col + ")"
	case "postgres":
		// timestamptz 按会话时区渲染，显式转 UTC 再格式化，避免受部署时区影响。
		return "to_char(" + col + " AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
	default: // mysql / mariadb
		return "DATE_FORMAT(" + col + ", '%Y-%m-%d')"
	}
}

// weekdayHourExpr 返回（周几 0=周日..6=周六，小时 0..23）的 SQL 表达式（UTC）。
func weekdayHourExpr(db *gorm.DB, col string) (string, string) {
	switch db.Dialector.Name() {
	case "sqlite":
		return "CAST(strftime('%w', " + col + ") AS INTEGER)",
			"CAST(strftime('%H', " + col + ") AS INTEGER)"
	case "postgres":
		return "EXTRACT(DOW FROM (" + col + " AT TIME ZONE 'UTC'))::int",
			"EXTRACT(HOUR FROM (" + col + " AT TIME ZONE 'UTC'))::int"
	default: // mysql：DAYOFWEEK 1=周日..7=周六，减 1 归一到 0=周日
		return "DAYOFWEEK(" + col + ") - 1", "HOUR(" + col + ")"
	}
}
