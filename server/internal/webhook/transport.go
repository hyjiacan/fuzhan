package webhook

import (
	"net"
	"net/http"
	"time"
)

// webhookHTTPClient 包级共享 HTTP 客户端，复用与接收方之间的 TCP/TLS 连接。
//
// 设计要点：
//   - 单次请求超时不放在 Client.Timeout 上（那会把整轮重试与退避都算进一个总超时），
//     而是由 sender 在每次尝试时用 context.WithTimeout 控制，保持原有「每次尝试独立超时」语义；
//   - 共享 Transport 后，所有端点共用同一份 TLS 配置（Go 默认证书校验）。
//     Webhook 配置本身没有 insecure_skip_verify 开关（该开关仅存在于 URL 上传/LDAP/OAuth2），
//     因此这里不做任何跳过校验的配置，默认校验语义保持不变；
//   - 每主机空闲连接 32，足以覆盖「多端点 + 同一接收方」的并发投递。
var webhookHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	},
}
