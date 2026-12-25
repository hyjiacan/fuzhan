package models

import (
	"mime/multipart"
	"strings"
	"time"
	"unicode/utf8"

	"fuzhan/internal/constants"

	"gorm.io/gorm"
)

// UploadStatus 上传会话状态
type UploadStatus string

const (
	UploadStatusPending    UploadStatus = "pending"     // 待处理
	UploadStatusInProgress UploadStatus = "in_progress" // 上传中
	UploadStatusExpired    UploadStatus = "expired"     // 已过期
	UploadStatusCompleted  UploadStatus = "completed"   // 已完成
	UploadStatusFailed     UploadStatus = "failed"      // 失败
	UploadStatusCancelled  UploadStatus = "cancelled"   // 已取消
)

// TargetType 上传目标类型
type TargetType string

const (
	TargetTypeRegular TargetType = "regular" // 普通文件
	TargetTypeTemp    TargetType = "temp"    // 临时文件
	TargetTypePrivate TargetType = "private" // 私有存储
)

// UploadSession 上传会话
type UploadSession struct {
	ID          uint         `gorm:"primaryKey" json:"id"`
	FileName    string       `gorm:"size:255;not null" json:"file_name"`             // 文件名
	FileSize    int64        `gorm:"not null" json:"file_size"`                      // 文件大小
	ChunkSize   int64        `gorm:"not null" json:"chunk_size"`                     // 分片大小
	TotalChunks int          `gorm:"not null" json:"total_chunks"`                   // 总分片数
	Checksum    string       `gorm:"size:64" json:"checksum"`                        // 文件校验和
	Status      UploadStatus `gorm:"size:20;not null;default:pending" json:"status"` // 会话状态
	TargetType  TargetType   `gorm:"size:20;not null;default:regular" json:"target_type"`
	TargetPath  string       `gorm:"size:512" json:"target_path"` // 目标路径
	TargetRoot  string       `gorm:"size:255" json:"target_root"` // 目标根目录
	// Overwritten 本次上传是否覆盖了已存在的目标文件（仅运行期使用，不落库）
	Overwritten bool   `gorm:"-" json:"overwritten,omitempty"`
	UserID      string `gorm:"size:64" json:"user_id"`             // 用户ID
	ClientIP    string `gorm:"size:45" json:"client_ip,omitempty"` // 上传者IP（用于公开文件归属放行）
	ChunkDir    string `gorm:"size:512" json:"chunk_dir"`          // 分片目录
	// Code 访问码（仅临时上传携带，32 位十六进制 128bit 熵，用于命名与分享/下载）
	Code string `gorm:"size:64" json:"code,omitempty"`
	// DeleteOnDownload 下载后自动删除（仅临时上传使用）
	DeleteOnDownload bool `gorm:"default:false" json:"delete_on_download,omitempty"`
	// ExtendOnDownload 下载后按最后下载时间顺延有效期（仅临时上传使用，单文件开关）
	ExtendOnDownload bool `gorm:"default:false" json:"extend_on_download,omitempty"`
	// ExpireDays 产物有效期天数（仅临时上传使用，0 表示沿用全局默认）
	ExpireDays int             `gorm:"not null;default:0" json:"expire_days,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	ExpiredAt  time.Time       `gorm:"index" json:"expired_at"` // 过期时间
	DeletedAt  gorm.DeletedAt  `gorm:"index" json:"deleted_at,omitempty"`
	Chunks     []UploadedChunk `gorm:"foreignKey:SessionID" json:"chunks,omitempty"`
}

// TableName 指定表名
func (UploadSession) TableName() string {
	return "upload_sessions"
}

// UploadedChunk 已上传分片
type UploadedChunk struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	SessionID     uint      `gorm:"not null;uniqueIndex:idx_session_chunk" json:"session_id"`  // 会话ID
	ChunkIndex    int       `gorm:"not null;uniqueIndex:idx_session_chunk" json:"chunk_index"` // 分片索引
	ChunkChecksum string    `gorm:"size:64" json:"chunk_checksum"`                             // 分片校验和
	ChunkSize     int64     `gorm:"not null" json:"chunk_size"`                                // 分片大小
	CreatedAt     time.Time `json:"created_at"`
}

// TableName 指定表名
func (UploadedChunk) TableName() string {
	return "uploaded_chunks"
}

// OperationRecord 操作类型常量
const (
	RecordStatusSuccess = "success" // 操作成功
	RecordStatusFailed  = "failed"  // 操作失败（行为分析失败/异常维度）

	// SourceType 下载来源类型，用于行为分析跨来源聚合
	SourceTypePublic  = "public"
	SourceTypePrivate = "private"
	SourceTypeTemp    = "temp"

	// Channel 操作渠道（operation_records.channel），区分「通过哪种接入方式」产生该操作。
	// 不设数据库默认值（见 OperationRecord.Channel 注释），各写入点显式赋值。
	ChannelWeb     = constants.ChannelWeb     // Web 页面与 /api/v1/web HTTP 接口
	ChannelFTP     = constants.ChannelFTP     // FTP 服务
	ChannelWebDAV  = constants.ChannelWebDAV  // WebDAV 服务
	ChannelOpenAPI = constants.ChannelOpenAPI // Open API（/api/v1/open）
)

// OperationRecord 操作记录
type OperationRecord struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	FileName string `gorm:"size:255;not null" json:"file_name"` // 文件名
	FileSize int64  `gorm:"not null" json:"file_size"`          // 文件大小
	FilePath string `gorm:"size:512;not null" json:"path"`      // 相对于根目录的文件路径
	FullPath string `gorm:"size:1024" json:"full_path"`         // 完整路径 rootName/filePath
	RootName string `gorm:"size:64;not null" json:"root_name"`  // 根目录名称
	FileType string `gorm:"size:50" json:"file_type"`           // 文件类型
	// Status 处理状态（success/failed），默认 success；失败维度分析依据此字段
	Status string `gorm:"size:10;not null;default:success" json:"status"`
	// FailReason 失败原因（仅 Status=failed 时填写，如 限流拦截/无效码/文件不存在 等）
	FailReason string `gorm:"size:255" json:"fail_reason"`
	// SourceType 下载来源类型（public/private/temp），用于行为分析跨来源聚合
	SourceType string `gorm:"size:16;default:public" json:"source_type"`
	// Channel 操作渠道（web/ftp/webdav/openapi），标识该操作经由哪种接入方式产生。
	// 不设数据库默认值：AutoMigrate 加列时会把存量行回填成默认值，导致历史 FTP 记录被误标为 web；
	// 因此各写入点显式赋值，历史存量保持为空（前端显示「-」）。
	// 为控制写放大不建索引（基数极低，对查询无选择性）。
	Channel string `gorm:"size:16" json:"channel"`
	// SourceID 来源文件记录ID（对应 file_records_public/private/temp 主键），0 表示未能关联
	SourceID uint `gorm:"default:0" json:"source_id"`
	// FileRecordID 关联的公共文件索引记录 ID，用于移动/重命名后身份关联
	FileRecordID uint   `gorm:"index" json:"file_record_id"`    // 公共文件索引记录 ID（0 表示未关联/历史数据）
	ClientIP     string `gorm:"size:45;index" json:"client_ip"` // 客户端IP
	// UserAgent 原始 User-Agent 头（截断到 512，与登录日志一致），用于行为分析的浏览器维度统计
	UserAgent string `gorm:"size:512" json:"user_agent"`
	// Browser 由 UserAgent 解析出的浏览器族（Chrome/Edge/Firefox/Safari/...），
	// 由 BeforeCreate 统一派生，供行为分析按浏览器分组，避免 GROUP BY 函数包裹 UA 导致全表扫描。
	// 不设默认值：AutoMigrate 加列会把存量行回填成默认值造成误标，历史存量保持为空。
	Browser    string     `gorm:"size:32" json:"browser"`
	UserID     string     `gorm:"size:64;index" json:"user_id"` // 用户ID
	UploadType TargetType `gorm:"size:20;not null;default:regular" json:"upload_type"`
	Action     string     `gorm:"size:20;default:upload;index" json:"action"` // 操作类型: upload, download, search, preview, delete, rename, mkdir
	// Overwritten 上传记录是否覆盖了已存在的同名文件（仅 action=upload 有意义）
	Overwritten bool   `gorm:"not null;default:false" json:"overwritten"`
	SearchQuery string `gorm:"size:255;index" json:"search_query"` // 搜索关键词
	// SearchWord 搜索关键词的小写规范化副本（仅 action=search 有意义）。
	// 热门关键词聚合直接按该列分组，避免 GROUP BY LOWER(search_query) 因函数包裹导致索引失效；
	// 由 BeforeCreate（新写入）与启动回填（存量）维护，属内部派生列，不对外输出。
	SearchWord string         `gorm:"size:256" json:"-"`
	UploadTime time.Time      `gorm:"not null;index" json:"upload_time"` // 上传时间
	CreatedAt  time.Time      `gorm:"index" json:"created_at"`           // 创建时间（用于统计查询）
	DeletedAt  gorm.DeletedAt `gorm:"index" json:"deleted_at,omitempty"`
	// DlEvent 下载统计签名：1=该记录为公开下载事件（action∈{download,download-by-hash} 且来源为公共）。
	// 写入侧在 BeforeCreate 计算，使行为分析查询退化为 dl_event/dl_ok 等值过滤，命中
	// (dl_event, created_at, dl_ok) 覆盖索引，避免每次对 action/source_type 做 OR/IN 表达式过滤。
	DlEvent int `gorm:"default:0" json:"-"`
	// DlOk 下载事件成功标志：仅 DlEvent=1 时有意义，1=成功，0=失败/异常（status 非法值归类为失败）。
	DlOk int `gorm:"default:0" json:"-"`
	// DlCounted 下载计数签名：1=该记录已计入 file_records_public.download_count。
	// 仅当一次请求既写入记录、又触发计数累加（公开来源、非预览、非断点续传/分段延续）时置位，
	// 由调用方显式设置（请求级条件无法在 BeforeCreate 中还原）。
	// 有了它，"下载次数"可由记录集唯一推导：删除记录后按 dl_counted 重算即可精确回退，不再只增不减。
	DlCounted int `gorm:"default:0" json:"-"`
	// Notes 当前关联文件的备注（查询时回填，不落库）
	Notes string `gorm:"-" json:"notes"`
}

// TableName 指定表名
func (OperationRecord) TableName() string {
	return "operation_records"
}

// BeforeCreate 写库前计算派生列：下载统计签名（供行为分析按等值列高效过滤）
// 与搜索关键词小写规范化列（供热门关键词聚合命中索引）。
// 覆盖所有经 GORM 写入操作记录的路径（异步有界记录器与同步回退直写）。
func (o *OperationRecord) BeforeCreate(_ *gorm.DB) error {
	o.DlEvent = 0
	if (o.Action == "download" || o.Action == "download-by-hash") &&
		(o.SourceType == SourceTypePublic || o.SourceType == "") {
		o.DlEvent = 1
	}
	o.DlOk = 0
	if o.Status == RecordStatusSuccess || o.Status == "" {
		o.DlOk = 1
	}
	o.SearchWord = NormalizeSearchWord(o.SearchQuery)
	o.UserAgent = TruncateUserAgent(o.UserAgent)
	o.Browser = ParseBrowser(o.UserAgent)
	return nil
}

// UserAgentMaxLength 与 OperationRecord.UserAgent 列宽（size:512）保持一致。
const UserAgentMaxLength = 512

// TruncateUserAgent 把 UA 截断到列宽，避免超长头导致写库失败。
func TruncateUserAgent(ua string) string {
	if len(ua) <= UserAgentMaxLength {
		return ua
	}
	return ua[:UserAgentMaxLength]
}

// BrowserUnknown 无法从 UA 识别浏览器族时的展示值。
const BrowserUnknown = "未知"

// ParseBrowser 从 User-Agent 解析浏览器族。
// 判定顺序按 UA 兼容性从具体到通用：Edge 同时含 Chrome 标识、Chrome 同时含 Safari 标识，
// 因此必须先匹配更特化的标识；空 UA 或无法识别时返回 BrowserUnknown。
func ParseBrowser(ua string) string {
	if ua == "" {
		return BrowserUnknown
	}
	low := strings.ToLower(ua)
	// 顺序敏感：Edg/ 必须早于 Chrome；OPR/ 必须早于 Chrome；Chrome 必须早于 Safari。
	switch {
	case strings.Contains(low, "edg/") || strings.Contains(low, "edge/"):
		return "Edge"
	case strings.Contains(low, "opr/") || strings.Contains(low, "opera"):
		return "Opera"
	case strings.Contains(low, "firefox/"):
		return "Firefox"
	case strings.Contains(low, "chrome/") || strings.Contains(low, "crios/"):
		return "Chrome"
	case strings.Contains(low, "safari/"):
		return "Safari"
	}
	// 常见命令行/下载工具（非浏览器），单独归类便于区分“真实浏览器访问”与“脚本拉取”。
	switch {
	case strings.Contains(low, "curl/"):
		return "curl"
	case strings.Contains(low, "wget/"):
		return "wget"
	case strings.Contains(low, "python-requests") || strings.Contains(low, "python/"):
		return "Python"
	case strings.Contains(low, "go-http-client"):
		return "Go"
	}
	return BrowserUnknown
}

// SearchWordMaxLength 与 OperationRecord.SearchWord 的列宽（size:256）保持一致。
const SearchWordMaxLength = 256

// NormalizeSearchWord 生成热门关键词聚合列的值：小写规范化并截断到列宽。
// 口径与旧查询的 LOWER(search_query) 一致（仅按小写合并，不做 Trim 等额外处理）；
// 少数语言的小写下转换会扩张字符数，截断可避免超出列宽导致写库失败。
func NormalizeSearchWord(query string) string {
	word := strings.ToLower(query)
	if utf8.RuneCountInString(word) <= SearchWordMaxLength {
		return word
	}
	return string([]rune(word)[:SearchWordMaxLength])
}

// UploadRequest 上传请求的数据结构
type UploadRequest struct {
	Dir      string `form:"dir" json:"dir" binding:"required,filepath,max=1024"`
	Filename string `form:"filename" json:"filename" binding:"required,filetype,max=255"`
	RootName string `form:"root_name" json:"root_name" binding:"required,max=255"`
	FileSize int64  `form:"file_size" json:"file_size" binding:"min=0"`
}

// CheckUploadStatusRequest 检查上传状态请求的数据结构
type CheckUploadStatusRequest struct {
	Filename string `form:"filename" json:"filename" binding:"required,filetype,max=255"`
	Dir      string `form:"dir" json:"dir" binding:"required,filepath,max=1024"`
	RootName string `form:"root_name" json:"root_name" binding:"required,max=255"`
	FileSize int64  `form:"file_size" json:"file_size" binding:"min=0"`
}

// UploadChunkRequest 上传分片请求的数据结构
type UploadChunkRequest struct {
	Filename    string                `form:"filename" json:"filename" binding:"required,filetype,max=255"`
	Chunk       *multipart.FileHeader `form:"chunk" binding:"required"`
	ChunkIndex  int                   `form:"chunk_index" json:"chunk_index" binding:"required,min=0"`
	TotalChunks int                   `form:"total_chunks" json:"total_chunks" binding:"required,min=1"`
	Checksum    string                `form:"checksum" json:"checksum" binding:"max=64"`
	Dir         string                `form:"dir" json:"dir" binding:"required,filepath,max=1024"`
	RootName    string                `form:"root_name" json:"root_name" binding:"required,max=255"`
	FileSize    int64                 `form:"file_size" json:"file_size" binding:"min=0"`
}

// FinalizeUploadRequest 完成分片上传请求的数据结构
type FinalizeUploadRequest struct {
	Filename    string `form:"filename" json:"filename" binding:"required,filetype,max=255"`
	Dir         string `form:"dir" json:"dir" binding:"required,filepath,max=1024"`
	RootName    string `form:"root_name" json:"root_name" binding:"required,max=255"`
	TotalChunks int    `form:"total_chunks" json:"total_chunks" binding:"required,min=1"`
	FileSize    int64  `form:"file_size" json:"file_size" binding:"min=0"`
}

// ExtendTempFileRequest 延长临时文件有效期请求的数据结构
type ExtendTempFileRequest struct {
	ExpireDate  string `json:"expire_date" binding:"max=32"`
	NeverExpire bool   `json:"never_expire"`
}

// UserInfo 用户信息结构体
type UserInfo struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}
