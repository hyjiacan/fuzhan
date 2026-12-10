package lite

import (
	"html/template"
	"sync"

	"fuzhan/internal/resources"
)

// 轻量版初始化页模板：与浏览/认证页一致，磁盘模板（internal/resources/setup_page.html）
// 存在时每次重新解析以支持免重启修改，否则使用嵌入模板并缓存解析结果。
var (
	setupTmplOnce   sync.Once
	setupTmplCached *template.Template
	setupTmplErr    error
)

// setupTmpl 返回初始化页模板。
func setupTmpl() (*template.Template, error) {
	content, fromDisk := resources.LiteSetupPageContent()
	if fromDisk {
		return template.New("setup").Parse(content)
	}
	setupTmplOnce.Do(func() {
		setupTmplCached, setupTmplErr = template.New("setup").Parse(content)
	})
	return setupTmplCached, setupTmplErr
}
