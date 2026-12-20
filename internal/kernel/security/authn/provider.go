// provider.go：Provider 化认证入口——凭证载体与 Provider 契约（接入面按需
// 组合 Provider：adminapi/clientapi/gateway 各自装配所需方案）。
package authn

import (
	"context"
)

// Credential 是请求侧凭证载体（transport 中间件从 HTTP 头翻译而来；
// provider 各取所需：JWT 只用 Token，HMAC 用 Method/Path/Headers）。
type Credential struct {
	Token   string            // Bearer 凭证 / HMAC 签名值
	Method  string            // HMAC：请求方法（签名串输入）
	Path    string            // HMAC：请求路径（签名串输入）
	Payload string            // HMAC：签名串第五段（定稿：GET=query 排序串/非 GET=body sha256 hex——edge 层构造）
	Headers map[string]string // HMAC：app-id/timestamp/nonce/body-sha256
}

// Scheme 常量（§8.1；Chain 按 scheme 分发，一个接入面 Chain 每方案一个实例）。
const (
	SchemeBearer = "bearer" // Admin/User/Service JWT
	SchemeHMAC   = "hmac"   // App HMAC
)

// Provider 是一种认证方案。
type Provider interface {
	// Scheme 是凭证方案标识（"bearer" | "hmac"；接入面按 scheme 分发）。
	Scheme() string
	// Authenticate 验证凭证并返回 Principal；失败返回领域错误
	// （ErrNoCredential/ErrInvalidToken/ErrExpiredToken/ErrRevokedToken），
	// 系统错误（吊销面 Redis 不可用等）原样透传。
	Authenticate(ctx context.Context, cred Credential) (Principal, error)
}
