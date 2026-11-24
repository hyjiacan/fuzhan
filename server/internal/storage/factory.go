package storage

import (
	"fmt"
	"net/http"
	"time"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/studio-b12/gowebdav"
)

// newRemoteTransport 远端存储共用的 HTTP Transport。
// 目标：提高单主机空闲连接复用上限（Go 默认仅 2，WebDAV 大目录并发时频繁握手），
// 并用 ResponseHeaderTimeout 兜住"连接已建立但服务端迟迟不响应"的挂起。
// 不设置 Client.Timeout：大文件下载/上传属正常长请求，应由调用方 ctx 控制。
func newRemoteTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 200
	tr.MaxIdleConnsPerHost = 64
	tr.IdleConnTimeout = 90 * time.Second
	tr.ResponseHeaderTimeout = 60 * time.Second
	return tr
}

// ConnConfig 后端存储通用连接配置。
// 对应配置文件 storage.s3 / storage.oss / storage.webdav 三节；不同后端只使用其中相关字段。
// 为避免 storage 包反向依赖 appconfig 形成循环，此处定义最小连接配置，由上层负责转换。
type ConnConfig struct {
	Endpoint  string // S3/OSS 端点，如 https://s3.amazonaws.com 或 oss-cn-hangzhou.aliyuncs.com
	AccessKey string // S3/OSS 访问密钥
	SecretKey string // S3/OSS 访问密钥
	Bucket    string // S3/OSS 桶名
	Region    string // S3 区域（MinIO 可留空）
	UseSSL    bool   // S3/MinIO 是否启用 HTTPS

	WebDAVURL      string // WebDAV 服务地址
	WebDAVUsername string // WebDAV 用户名
	WebDAVPassword string // WebDAV 密码
}

// NewStorageFromConfig 根据后端类型创建对应存储实例。
//
// backend 取值：local / s3 / minio / oss / webdav。
// rootPath 为本逻辑存储实例的根：本地后端为磁盘根目录；远端后端为虚拟前缀。
func NewStorageFromConfig(backend, rootPath string, cfg ConnConfig) (Storage, error) {
	switch backend {
	case "local":
		return NewLocalStorage(rootPath), nil

	case "s3", "minio":
		// 复用 minio 自带的 DefaultTransport（保留 DisableCompression、TLS 下限、
		// SSL_CERT_FILE 处理及 30s 拨号 / 1min 响应头超时），仅上调空闲连接池，
		// 避免并发访问同一存储时反复建连。
		transport, terr := minio.DefaultTransport(cfg.UseSSL)
		if terr != nil {
			return nil, fmt.Errorf("创建 S3/MinIO Transport 失败: %w", terr)
		}
		transport.MaxIdleConns = 200
		transport.MaxIdleConnsPerHost = 64
		transport.IdleConnTimeout = 90 * time.Second
		client, err := minio.New(cfg.Endpoint, &minio.Options{
			Creds:     credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
			Secure:    cfg.UseSSL,
			Region:    cfg.Region,
			Transport: transport,
		})
		if err != nil {
			return nil, fmt.Errorf("创建 S3/MinIO 客户端失败: %w", err)
		}
		return NewS3Storage(client, cfg.Bucket, rootPath), nil

	case "oss":
		// OSS SDK 默认 Transport 已带超时（连接 30s / 读写 60s / 响应头 60s /
		// 空闲连接 50s）与充足的空闲连接数（单主机 100），且按每次读写重置
		// deadline（timeoutConn）。此处若注入自定义 http.Client 反而会丢掉这些
		// 逐次读写超时，因此保持 SDK 默认配置，不做覆盖。
		client, err := oss.New(cfg.Endpoint, cfg.AccessKey, cfg.SecretKey)
		if err != nil {
			return nil, fmt.Errorf("创建 OSS 客户端失败: %w", err)
		}
		return NewOSSStorage(client, cfg.Bucket, rootPath)

	case "webdav":
		client := gowebdav.NewClient(cfg.WebDAVURL, cfg.WebDAVUsername, cfg.WebDAVPassword)
		// gowebdav 未注入 Transport 时走 http.DefaultTransport（单主机空闲连接仅 2），
		// 大目录并发访问会频繁重建连接。
		client.SetTransport(newRemoteTransport())
		return NewWebDAVStorage(client, rootPath), nil

	default:
		return nil, fmt.Errorf("不支持的存储后端类型: %s", backend)
	}
}
