// Package api 是 storage 模块的跨模块端口（下游模块 import 本包即可消费
// 对象存储直传能力；禁止 import application/domain）。
package api

import (
	"context"
	"io"
	"time"
)

// UploadService 是对象存储直传端口（注册名 `storage.UploadService`）：
//
//	up, err := module.ResolveAs[storageapi.UploadService](registry.Services, "storage.UploadService")
//	cred, err := up.Credentials(ctx, storageapi.CredentialsRequest{FileName: "a.png", MimeType: "image/png"})
//	// 客户端按 cred.UploadURL 直传，完成后：
//	key, err := up.Complete(ctx, cred.RecordID, cred.Secret)
type UploadService interface {
	// Credentials 签发直传凭证（presigned PUT + 完成校验 secret）。
	Credentials(ctx context.Context, req CredentialsRequest) (*Credentials, error)
	// Complete 确认上传完成（HMAC 校验）；返回对象 key（业务侧持久化该 key）。
	Complete(ctx context.Context, recordID, secret string) (objectKey string, err error)
	// Put 服务端写入小文件并返回稳定公开 URL（content 图片上传消费）。
	Put(ctx context.Context, req PutRequest) (PutResult, error)
}

// PutRequest 是服务端上传请求。
type PutRequest struct {
	FileName     string
	MimeType     string
	Size         int64
	Body         io.Reader
	BusinessType string
	BusinessID   string
	UploaderID   string
	UploaderIP   string
}

// PutResult 是服务端上传结果。
type PutResult struct {
	ObjectKey string
	FileURL   string
	FileSize  int64
	MimeType  string
}

// DownloadService 是对象下载端口（注册名 `storage.DownloadService`）——下游
// 服务端产物分发的短时下载 URL（presigned GET，免公开读桶）：
//
//	dl, err := module.ResolveAs[storageapi.DownloadService](registry.Services, "storage.DownloadService")
//	u, err := dl.URL(ctx, "policy/abc.pdf", 5*time.Minute)
//
// 边界：仅签到配置的 bucket/key；ttl 0=默认（配置 storage.download_ttl_seconds，
// 默认 5m），请求值夹在 [30s, 配置上限]；key 可按 storage.download_prefixes
// 前缀白名单约束（空=不限）；对象必须存在（Stat）。**业务归属/授权由调用方决定**
// （基座不做 license/策略语义）；client 端点端点调用方为已认证用户。
type DownloadService interface {
	// URL 签发对象下载 URL；返回过期时刻（UTC）。
	URL(ctx context.Context, objectKey string, ttl time.Duration) (DownloadURL, error)
}

// DownloadURL 是下载 URL 投影。
type DownloadURL struct {
	URL       string    // presigned GET URL
	ObjectKey string    // 规范化后的对象 key
	ExpiresAt time.Time // 过期时刻（UTC）
}

// CredentialsRequest 是凭证申请参数（ConfigID 空=使用默认存储配置）。
type CredentialsRequest struct {
	ConfigID     string
	FileName     string
	MimeType     string
	BusinessType string // 业务分类（用于记录归类/清理策略）
	BusinessID   string
	UploaderID   string // 上传者身份（审计面）
	UploaderIP   string
}

// Credentials 是直传凭证（客户端按 UploadURL+Headers 发起 PUT）。
type Credentials struct {
	RecordID  string            // 直传记录 ID（Complete 时回传）
	UploadURL string            // presigned PUT URL
	ObjectKey string            // 对象 key（Complete 返回一致值）
	Secret    string            // 完成校验 secret（HMAC，防伪造 complete）
	Headers   map[string]string // PUT 需要携带的头
	ExpiresAt time.Time         // 凭证过期时间
}
