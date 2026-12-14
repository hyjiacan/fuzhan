// Package branding 站点品牌图（自定义 logo / favicon）的校验、落盘与地址生成。
//
// 只允许通过上传图片设置：
//   - logo：PNG / JPEG / WEBP / SVG，单文件 ≤ 200KB，位图边长 ≤ 2048；
//   - favicon：PNG / SVG / ICO，单文件 ≤ 200KB，位图边长 ≤ 512。
//
// 文件存放在 ${work_dir}/data/branding 下，文件名带时间戳，因此 URL 天然带版本，
// 可安全使用长缓存；配置里只保存文件名（空串表示使用内置默认图）。
package branding

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"fuzhan/internal/appconfig"
)

// 品牌图类型
const (
	KindLogo    = "logo"
	KindFavicon = "favicon"
)

// MaxFileSize 单张品牌图的体积上限（200KB）。
// 对 logo/favicon 而言这已经相当宽松，足以覆盖 4K 以内的矢量图与高分辨率位图。
const MaxFileSize = 200 << 10

// 位图（非 SVG）最大边长
const (
	maxLogoDimension    = 2048
	maxFaviconDimension = 512
)

// 文件名白名单：kind-时间戳.扩展名，避免路径穿越
var fileNamePattern = regexp.MustCompile(`^(logo|favicon)-\d{14}\.[a-z0-9]{2,4}$`)

// spec 单类品牌图的允许格式与尺寸上限
type spec struct {
	formats  []string
	maxDim   int
	label    string
	extAllow string
}

// specOf 返回指定类型的限制，类型非法时返回 false
func specOf(kind string) (spec, bool) {
	switch kind {
	case KindLogo:
		return spec{
			formats:  []string{"png", "jpg", "webp", "svg"},
			maxDim:   maxLogoDimension,
			label:    "Logo",
			extAllow: "PNG / JPEG / WEBP / SVG",
		}, true
	case KindFavicon:
		return spec{
			formats:  []string{"png", "svg", "ico"},
			maxDim:   maxFaviconDimension,
			label:    "Favicon",
			extAllow: "PNG / SVG / ICO",
		}, true
	}
	return spec{}, false
}

// ValidKind 判断品牌图类型是否合法
func ValidKind(kind string) bool {
	_, ok := specOf(kind)
	return ok
}

// Validate 校验上传内容，返回实际格式（以文件魔数为准，不信任扩展名）。
// 校验失败返回可直接展示给用户的中文错误。
func Validate(kind string, data []byte) (string, error) {
	sp, ok := specOf(kind)
	if !ok {
		return "", errors.New("品牌图类型无效")
	}
	if len(data) == 0 {
		return "", errors.New("上传内容为空")
	}
	if len(data) > MaxFileSize {
		return "", fmt.Errorf("%s 文件大小不能超过 %dKB", sp.label, MaxFileSize>>10)
	}

	format, width, height, err := detect(data)
	if err != nil {
		return "", fmt.Errorf("%s 仅支持 %s 格式", sp.label, sp.extAllow)
	}

	allowed := false
	for _, f := range sp.formats {
		if f == format {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", fmt.Errorf("%s 仅支持 %s 格式", sp.label, sp.extAllow)
	}

	// SVG 为矢量图，不校验像素尺寸
	if format != "svg" && (width > sp.maxDim || height > sp.maxDim) {
		return "", fmt.Errorf("%s 尺寸不能超过 %d×%d，当前为 %d×%d", sp.label, sp.maxDim, sp.maxDim, width, height)
	}
	return format, nil
}

// Dir 品牌图存放目录
func Dir() string {
	return filepath.Join(appconfig.GetDataDir(), "branding")
}

// Save 校验并落盘，返回生成的文件名（形如 logo-20240101120000.png）。
// 调用方负责用 Apply 写回配置并清理旧文件。
func Save(kind string, data []byte) (string, error) {
	format, err := Validate(kind, data)
	if err != nil {
		return "", err
	}
	dir := Dir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", errors.New("创建品牌图目录失败: " + err.Error())
	}
	name := fmt.Sprintf("%s-%s.%s", kind, time.Now().UTC().Format("20060102150405"), format)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
		return "", errors.New("保存品牌图失败: " + err.Error())
	}
	return name, nil
}

// Path 返回合法文件名的磁盘路径；文件名不合法时返回 false
func Path(fileName string) (string, bool) {
	if !fileNamePattern.MatchString(fileName) {
		return "", false
	}
	return filepath.Join(Dir(), fileName), true
}

// ContentType 返回品牌图的响应类型
func ContentType(fileName string) string {
	switch strings.ToLower(filepath.Ext(fileName)) {
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	}
	return "application/octet-stream"
}

// URL 生成公开访问地址，文件名为空时返回空串（表示使用内置默认图）
func URL(fileName string) string {
	if fileName == "" {
		return ""
	}
	return "/branding/" + fileName
}

// URLOr 生成公开访问地址，未配置时回落到 fallback
func URLOr(fileName, fallback string) string {
	if u := URL(fileName); u != "" {
		return u
	}
	return fallback
}

// LogoURL 当前自定义 Logo 地址（未设置返回空串）
func LogoURL() string {
	return URL(strings.TrimSpace(appconfig.GetConfig().App.Logo))
}

// FaviconURL 当前自定义 favicon 地址（未设置返回空串）
func FaviconURL() string {
	return URL(strings.TrimSpace(appconfig.GetConfig().App.Favicon))
}

// LogoURLOr 当前 Logo 地址，未设置时回落到 fallback（页面渲染用）
func LogoURLOr(fallback string) string {
	if u := LogoURL(); u != "" {
		return u
	}
	return fallback
}

// FaviconURLOr 当前 favicon 地址，未设置时回落到 fallback（页面渲染用）
func FaviconURLOr(fallback string) string {
	if u := FaviconURL(); u != "" {
		return u
	}
	return fallback
}

// Apply 把文件名写入配置并落盘，随后删除旧的品牌图文件。
// fileName 为空表示清除自定义图（回落内置默认图）。
func Apply(kind, fileName string) error {
	var key string
	appconfig.LockConfig()
	switch kind {
	case KindLogo:
		key = "app.logo"
	case KindFavicon:
		key = "app.favicon"
	default:
		appconfig.UnlockConfig()
		return errors.New("品牌图类型无效")
	}

	old := appconfig.GlobalConfig.App.Logo
	if kind == KindFavicon {
		old = appconfig.GlobalConfig.App.Favicon
	}

	updates := appconfig.NewConfigUpdates().Add(key, fileName)
	if err := updates.Apply(appconfig.ConfigPath); err != nil {
		appconfig.UnlockConfig()
		return errors.New("保存配置失败: " + err.Error())
	}
	if kind == KindLogo {
		appconfig.GlobalConfig.App.Logo = fileName
	} else {
		appconfig.GlobalConfig.App.Favicon = fileName
	}
	appconfig.UnlockConfig()

	// 写盘成功后再清理旧文件，避免保存失败时把仍在使用的图删掉
	if old != "" && old != fileName {
		RemoveFile(old)
	}
	return nil
}

// RemoveFile 删除品牌图文件，不存在或文件名非法时静默忽略。
func RemoveFile(fileName string) {
	if p, ok := Path(fileName); ok {
		_ = os.Remove(p)
	}
}

// detect 按文件魔数识别格式，并解析位图宽高（SVG 返回 0,0）。
func detect(data []byte) (format string, width, height int, err error) {
	switch {
	case len(data) >= 24 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		return "png", int(binary.BigEndian.Uint32(data[16:20])), int(binary.BigEndian.Uint32(data[20:24])), nil
	case len(data) >= 4 && data[0] == 0xFF && data[1] == 0xD8:
		w, h, ok := jpegSize(data)
		if !ok {
			return "", 0, 0, errors.New("解析 JPEG 尺寸失败")
		}
		return "jpg", w, h, nil
	case len(data) >= 30 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		w, h, ok := webpSize(data)
		if !ok {
			return "", 0, 0, errors.New("解析 WEBP 尺寸失败")
		}
		return "webp", w, h, nil
	case len(data) >= 6 && data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0:
		w, h, ok := icoSize(data)
		if !ok {
			return "", 0, 0, errors.New("解析 ICO 尺寸失败")
		}
		return "ico", w, h, nil
	case isSVG(data):
		return "svg", 0, 0, nil
	}
	return "", 0, 0, errors.New("无法识别的图片格式")
}

// isSVG 判断内容是否为 SVG：跳过 BOM/空白/XML 声明后出现 <svg 标签。
func isSVG(data []byte) bool {
	limit := len(data)
	if limit > 4096 {
		limit = 4096
	}
	s := strings.ToLower(strings.TrimPrefix(string(data[:limit]), "\xef\xbb\xbf"))
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<svg") {
		return true
	}
	if strings.HasPrefix(s, "<?xml") {
		if idx := strings.Index(s, "<svg"); idx >= 0 && idx < 2048 {
			return true
		}
	}
	return false
}

// jpegSize 扫描 JPEG 段，读取 SOF 中的宽高。
func jpegSize(data []byte) (int, int, bool) {
	i := 2
	for i+9 < len(data) {
		if data[i] != 0xFF {
			i++
			continue
		}
		marker := data[i+1]
		// 填充字节
		if marker == 0xFF {
			i++
			continue
		}
		// 无长度字段的标记
		if marker == 0xD8 || marker == 0xD9 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			i += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if segLen < 2 {
			return 0, 0, false
		}
		// SOF0..SOF15，排除 DHT(C4)/JPG(C8)/DAC(CC)
		if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
			if i+9 > len(data) {
				return 0, 0, false
			}
			h := int(binary.BigEndian.Uint16(data[i+5 : i+7]))
			w := int(binary.BigEndian.Uint16(data[i+7 : i+9]))
			return w, h, true
		}
		i += 2 + segLen
	}
	return 0, 0, false
}

// webpSize 解析 WEBP 的 VP8 / VP8L / VP8X 三种位流头。
func webpSize(data []byte) (int, int, bool) {
	if len(data) < 30 {
		return 0, 0, false
	}
	switch string(data[12:16]) {
	case "VP8 ":
		// 关键帧起始码 0x9d 0x01 0x2a 后为宽高（低 14 位）
		if len(data) < 30 {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3FFF)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3FFF)
		return w, h, true
	case "VP8L":
		// 1 字节签名 + 14 位宽-1 + 14 位高-1
		if len(data) < 25 {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		w := int(bits&0x3FFF) + 1
		h := int((bits>>14)&0x3FFF) + 1
		return w, h, true
	case "VP8X":
		// 24 位宽高（均需 +1）
		if len(data) < 30 {
			return 0, 0, false
		}
		w := int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16) + 1
		h := int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16) + 1
		return w, h, true
	}
	return 0, 0, false
}

// icoSize 读取 ICO 目录第一项的宽高（0 表示 256）。
func icoSize(data []byte) (int, int, bool) {
	if len(data) < 22 {
		return 0, 0, false
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count == 0 {
		return 0, 0, false
	}
	w := int(data[6])
	h := int(data[7])
	if w == 0 {
		w = 256
	}
	if h == 0 {
		h = 256
	}
	return w, h, true
}
