package utils

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func newPageContext(target string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", target, nil)
	return c
}

func TestParsePaginationDefaults(t *testing.T) {
	q := ParsePagination(newPageContext("/list"), 20, 100)
	if q.Page != 1 || q.PageSize != 20 {
		t.Fatalf("默认值应为 page=1 page_size=20，实际 page=%d page_size=%d", q.Page, q.PageSize)
	}
}

func TestParsePaginationExplicit(t *testing.T) {
	q := ParsePagination(newPageContext("/list?page=3&page_size=50"), 20, 100)
	if q.Page != 3 || q.PageSize != 50 {
		t.Fatalf("显式传值应为 page=3 page_size=50，实际 page=%d page_size=%d", q.Page, q.PageSize)
	}
}

func TestParsePaginationInvalidString(t *testing.T) {
	q := ParsePagination(newPageContext("/list?page=abc&page_size=xyz"), 20, 100)
	if q.Page != 1 || q.PageSize != 20 {
		t.Fatalf("非法字符串应回落默认值，实际 page=%d page_size=%d", q.Page, q.PageSize)
	}
}

func TestParsePaginationPageLessThanOne(t *testing.T) {
	q := ParsePagination(newPageContext("/list?page=0&page_size=10"), 20, 100)
	if q.Page != 1 || q.PageSize != 10 {
		t.Fatalf("page<1 应置 1，实际 page=%d page_size=%d", q.Page, q.PageSize)
	}
}

func TestParsePaginationPageSizeOverLimit(t *testing.T) {
	q := ParsePagination(newPageContext("/list?page=2&page_size=101"), 20, 100)
	if q.Page != 2 || q.PageSize != 20 {
		t.Fatalf("page_size 超上限应回落默认值，实际 page=%d page_size=%d", q.Page, q.PageSize)
	}
}

func TestParsePaginationPageSizeZero(t *testing.T) {
	q := ParsePagination(newPageContext("/list?page_size=0"), 20, 100)
	if q.Page != 1 || q.PageSize != 20 {
		t.Fatalf("page_size=0 应回落默认值，实际 page=%d page_size=%d", q.Page, q.PageSize)
	}
}
