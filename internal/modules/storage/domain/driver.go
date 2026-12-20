// driver.go：对象存储驱动契约（精神——S3 通用协议内置驱动
// （minio-go，Apache 2.0，兼容 AWS S3/MinIO/其他 S3 端点）；厂商专用驱动
// 下游按本契约自写 Register 注册）。
package domain

import (
	"context"
	"io"
	"time"
)

// PresignedPut 是直传凭证（客户端 PUT 到 UploadURL——ObjectKey 即目标位置）。
type PresignedPut struct {
	URL       string
	Method    string
	Headers   map[string]string // 必带请求头（Content-Type 等）
	ExpiresAt time.Time
}

// PresignedGet 是对象下载凭证（短时 GET URL——受控 bucket，无需公开读）。
type PresignedGet struct {
	URL       string
	Method    string
	ExpiresAt time.Time
}

// ObjectMeta 是对象元数据（complete 校验大小 + 下载存在性共用）。
type ObjectMeta struct {
	Size int64
}

// StorageDriver 是对象存储驱动契约（每配置一实例——endpoint/bucket/凭据绑定）。
type StorageDriver interface {
	// PresignPut 签发直传 PUT URL（expires 内有效；content-type 参与签名）。
	PresignPut(ctx context.Context, objectKey, contentType string, expires time.Duration) (PresignedPut, error)
	// PutObject 服务端写对象（小文件后端直传——content 图片上传消费）。
	PutObject(ctx context.Context, objectKey, contentType string, body io.Reader, size int64) error
	// PresignGet 签发对象下载 GET URL（expires 内有效；不强制公开读桶）。
	PresignGet(ctx context.Context, objectKey string, expires time.Duration) (PresignedGet, error)
	// Stat 探测对象元数据（exists=false=对象不存在；下载前存在性校验 +
	// complete 大小校验）。驱动故障包装 domain.ErrDriverFailure。
	Stat(ctx context.Context, objectKey string) (meta ObjectMeta, exists bool, err error)
	// ReadPrefix 读取对象前 maxBytes 字节（complete 文件头 MIME 嗅探）。
	ReadPrefix(ctx context.Context, objectKey string, maxBytes int64) ([]byte, error)
	// Delete 删除对象（cleanup 面）。
	Delete(ctx context.Context, objectKey string) error
	// PublicURL 对象访问 URL（自定义域名优先——公开读场景）。
	PublicURL(objectKey string) string
}

// BatchDeleter 是可选批量删除扩展（S3 驱动实现；cleanup 按配置分块批量删除）。
// DeleteBatch 返回失败 key → 错误；未出现在返回 map 的 key 视为已确认删除。
// 未实现该接口的驱动退回逐对象 Delete（兼容下游自定义驱动）。
type BatchDeleter interface {
	DeleteBatch(ctx context.Context, objectKeys []string) map[string]error
}
