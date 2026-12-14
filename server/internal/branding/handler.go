package branding

import (
	"io"
	"net/http"
	"os"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/utils"

	"github.com/gin-gonic/gin"
)

// 内置默认图（前端构建产物中的静态资源），未上传自定义图时回落到此处。
const (
	defaultLogo    = "/assets/icons/logo.svg"
	defaultFavicon = "/assets/icons/logo.svg"
)

// Serve 处理 GET /branding/:name 公开读取。
//   - /branding/logo、/branding/favicon：按当前配置解析，未设置时 302 到内置默认图，
//     便于 HTML/前端写死固定地址；
//   - /branding/logo-20240101120000.png：文件名自带版本，可长缓存。
func Serve(c *gin.Context) {
	name := c.Param("name")

	// 别名入口：始终指向"当前"品牌图
	if kind := aliasKind(name); kind != "" {
		fileName := fileNameOf(kind)
		if fileName == "" {
			c.Redirect(http.StatusFound, defaultOf(kind))
			return
		}
		// 固定地址的内容可能被替换，必须每次回源校验
		c.Header("Cache-Control", "no-cache")
		serveFile(c, fileName)
		return
	}

	// 带版本的文件名不可变，允许浏览器长缓存
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	serveFile(c, name)
}

// serveFile 输出品牌图文件；文件名非法或文件缺失时 404（防止路径穿越）。
func serveFile(c *gin.Context, fileName string) {
	p, ok := Path(fileName)
	if !ok {
		utils.HandleNotFound(c, "图片不存在")
		return
	}
	if _, err := os.Stat(p); err != nil {
		utils.HandleNotFound(c, "图片不存在")
		return
	}
	c.Header("Content-Type", ContentType(fileName))
	c.File(p)
}

// Upload 处理 POST .../branding/:kind 上传（管理端与初始化阶段共用）。
// 表单字段名为 file，服务端重新校验格式、体积与尺寸，不信任前端预校验结果。
func Upload(c *gin.Context) {
	kind := c.Param("kind")
	if !ValidKind(kind) {
		utils.HandleBadRequest(c, "品牌图类型无效，仅支持 logo / favicon", nil)
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		utils.HandleBadRequest(c, "请选择要上传的图片", nil)
		return
	}
	if fh.Size > MaxFileSize {
		utils.HandleBadRequest(c, "图片大小不能超过 200KB", nil)
		return
	}
	f, err := fh.Open()
	if err != nil {
		utils.HandleBadRequest(c, "读取上传图片失败", nil)
		return
	}
	defer f.Close()
	// 多读 1 字节：Size 为客户端声明值，不能只依赖它判断超限
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		utils.HandleBadRequest(c, "读取上传图片失败", nil)
		return
	}
	if len(data) > MaxFileSize {
		utils.HandleBadRequest(c, "图片大小不能超过 200KB", nil)
		return
	}

	name, err := Save(kind, data)
	if err != nil {
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}
	if err := Apply(kind, name); err != nil {
		// 配置写入失败时删掉刚落盘的新文件，避免残留孤儿文件
		RemoveFile(name)
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "已更新", gin.H{"url": URL(name)})
}

// Delete 处理 DELETE .../branding/:kind 恢复内置默认图。
func Delete(c *gin.Context) {
	kind := c.Param("kind")
	if !ValidKind(kind) {
		utils.HandleBadRequest(c, "品牌图类型无效，仅支持 logo / favicon", nil)
		return
	}
	if err := Apply(kind, ""); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "已恢复默认图", nil)
}

// aliasKind 把 /branding/logo、/branding/favicon 解析为品牌图类型，其它名称返回空
func aliasKind(name string) string {
	if ValidKind(name) {
		return name
	}
	return ""
}

// fileNameOf 读取当前配置中的品牌图文件名
func fileNameOf(kind string) string {
	app := appconfig.GetConfig().App
	switch kind {
	case KindLogo:
		return strings.TrimSpace(app.Logo)
	case KindFavicon:
		return strings.TrimSpace(app.Favicon)
	}
	return ""
}

// defaultOf 内置默认图地址
func defaultOf(kind string) string {
	if kind == KindFavicon {
		return defaultFavicon
	}
	return defaultLogo
}
