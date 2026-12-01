package utils

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// PageQuery 分页参数
type PageQuery struct {
	Page     int
	PageSize int
}

// ParsePagination 解析 page / page_size。defSize 为默认每页数量，maxSize 为允许的最大值；
// 非法值（非数字、<=0）与超限值回落为 defSize / 1。
func ParsePagination(c *gin.Context, defSize, maxSize int) PageQuery {
	if defSize <= 0 {
		defSize = 20
	}
	if maxSize <= 0 {
		maxSize = 100
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}

	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", strconv.Itoa(defSize)))
	if pageSize < 1 || pageSize > maxSize {
		pageSize = defSize
	}

	return PageQuery{Page: page, PageSize: pageSize}
}

// PageResult 构造统一的列表响应体（items / total / page / page_size）
func PageResult(items any, total int64, q PageQuery) gin.H {
	return gin.H{
		"items":     items,
		"total":     total,
		"page":      q.Page,
		"page_size": q.PageSize,
	}
}
