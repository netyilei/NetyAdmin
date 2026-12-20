// drivers.go：S3 通用协议驱动（minio-go 实现 domain.StorageDriver——
// 兼容 AWS S3/MinIO/其他 S3 兼容端点；精神「通用协议优先」）。
package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/netyilei/netyadmin/internal/modules/storage/domain"
)

// s3Driver 是 S3 通用协议驱动实现（单配置单实例——ConfigID 绑定）。
type s3Driver struct {
	scheme string // http/https（endpoint scheme）
	host   string // 纯 host（无 scheme——virtual-host 拼接用）
	bucket string
	domain string // 自定义域名（空=endpoint/bucket 拼接）
	lookup minio.BucketLookupType
	client *minio.Client
}

// bucketLookupOf 映射 domain 寻址风格 → minio-go 寻址常量（空/path=默认 path——
// MinIO 兼容；virtual-host=虚拟主机域名——COS 等 S3 兼容服务强制）。
func bucketLookupOf(l domain.StorageBucketLookup) minio.BucketLookupType {
	if l == domain.LookupVirtualHost {
		return minio.BucketLookupDNS
	}
	return minio.BucketLookupPath
}

// newS3Driver 构造 S3 驱动（secure=endpoint 是否 https——由 endpoint scheme 判定）。
func newS3Driver(cfg domain.StorageConfig) (*s3Driver, error) {
	secure := strings.HasPrefix(cfg.Endpoint, "https://")
	scheme := "http"
	if secure {
		scheme = "https"
	}
	host := strings.TrimPrefix(strings.TrimPrefix(cfg.Endpoint, "https://"), "http://")
	cli, err := minio.New(host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       secure,
		Region:       cfg.Region,
		BucketLookup: bucketLookupOf(cfg.BucketLookup),
	})
	if err != nil {
		return nil, fmt.Errorf("storage: s3 client: %w", err)
	}
	return &s3Driver{
		scheme: scheme, host: host, bucket: cfg.Bucket,
		domain: cfg.Domain, lookup: bucketLookupOf(cfg.BucketLookup), client: cli,
	}, nil
}

// PresignPut 实现 domain.StorageDriver（presigned PUT——Headers 回显约定值）。
func (d *s3Driver) PresignPut(ctx context.Context, objectKey, contentType string, expires time.Duration) (domain.PresignedPut, error) {
	// 注意（B4 语义声明）：minio-go v7 PresignedPutObject 仅签 host——
	// Content-Type 不参与签名，服务端无法强制 PUT 类型；AllowedTypes 是
	// 签发面软策略（签发时校验 MIME 白名单），非传输面强制。
	u, err := d.client.PresignedPutObject(ctx, d.bucket, objectKey, expires)
	if err != nil {
		return domain.PresignedPut{}, fmt.Errorf("storage: presign put: %w", err)
	}
	return domain.PresignedPut{
		URL:     u.String(),
		Method:  "PUT",
		Headers: map[string]string{"Content-Type": contentType},
		// UTC 显式（S3 SigV4 签名过期时刻即 UTC——本地时区直加会漂移过期窗口）
		ExpiresAt: time.Now().UTC().Add(expires),
	}, nil
}

// PutObject 实现 domain.StorageDriver（服务端写对象——content 图片上传）。
func (d *s3Driver) PutObject(ctx context.Context, objectKey, contentType string, body io.Reader, size int64) error {
	if _, err := d.client.PutObject(ctx, d.bucket, objectKey, body, size,
		minio.PutObjectOptions{ContentType: contentType}); err != nil {
		return fmt.Errorf("%w: put object: %w", domain.ErrDriverFailure, err)
	}
	return nil
}

// PresignGet 实现 domain.StorageDriver（presigned GET——短时下载 URL）。
func (d *s3Driver) PresignGet(ctx context.Context, objectKey string, expires time.Duration) (domain.PresignedGet, error) {
	u, err := d.client.PresignedGetObject(ctx, d.bucket, objectKey, expires, nil)
	if err != nil {
		return domain.PresignedGet{}, fmt.Errorf("%w: presign get: %w", domain.ErrDriverFailure, err)
	}
	return domain.PresignedGet{
		URL:       u.String(),
		Method:    "GET",
		ExpiresAt: time.Now().UTC().Add(expires),
	}, nil
}

// Stat 实现 domain.StorageDriver（对象元数据；NoSuchKey/NoSuchObject 细分）。
func (d *s3Driver) Stat(ctx context.Context, objectKey string) (domain.ObjectMeta, bool, error) {
	info, err := d.client.StatObject(ctx, d.bucket, objectKey, minio.StatObjectOptions{})
	if err == nil {
		return domain.ObjectMeta{Size: info.Size}, true, nil
	}
	resp := minio.ToErrorResponse(err)
	if resp.Code == "NoSuchKey" || resp.Code == "NoSuchObject" {
		return domain.ObjectMeta{}, false, nil
	}
	return domain.ObjectMeta{}, false, fmt.Errorf("%w: stat object: %w", domain.ErrDriverFailure, err)
}

// ReadPrefix 实现 domain.StorageDriver（range GET 前 maxBytes 字节，供 complete
// 文件头 MIME 嗅探；不下载整对象）。
func (d *s3Driver) ReadPrefix(ctx context.Context, objectKey string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("%w: read prefix invalid maxBytes %d", domain.ErrDriverFailure, maxBytes)
	}
	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(0, maxBytes-1); err != nil {
		return nil, fmt.Errorf("%w: read prefix range: %w", domain.ErrDriverFailure, err)
	}
	obj, err := d.client.GetObject(ctx, d.bucket, objectKey, opts)
	if err != nil {
		return nil, fmt.Errorf("%w: read prefix open: %w", domain.ErrDriverFailure, err)
	}
	defer obj.Close()
	b, err := io.ReadAll(io.LimitReader(obj, maxBytes))
	if err != nil {
		resp := minio.ToErrorResponse(err)
		if resp.Code == "NoSuchKey" || resp.Code == "NoSuchObject" {
			return nil, domain.ErrObjectNotFound
		}
		return nil, fmt.Errorf("%w: read prefix: %w", domain.ErrDriverFailure, err)
	}
	return b, nil
}

// Delete 实现 domain.StorageDriver（cleanup Job 孤儿对象删除消费——B3）。
func (d *s3Driver) Delete(ctx context.Context, objectKey string) error {
	return d.client.RemoveObject(ctx, d.bucket, objectKey, minio.RemoveObjectOptions{})
}

// DeleteBatch 实现 domain.BatchDeleter（S3 Multi-Object Delete 批量删除；
// 返回失败 key → 错误；取消/全局错误时未确认 key 一律标记失败，避免误置态）。
func (d *s3Driver) DeleteBatch(ctx context.Context, objectKeys []string) map[string]error {
	failures := make(map[string]error)
	if len(objectKeys) == 0 {
		return failures
	}
	// 预填缓冲通道：自定义/非法 bucket 导致 RemoveObjectsWithResult 提前返回时
	// 不留下阻塞的发送 goroutine。
	objs := make(chan minio.ObjectInfo, len(objectKeys))
	for _, key := range objectKeys {
		objs <- minio.ObjectInfo{Key: key}
	}
	close(objs)
	confirmed := make(map[string]bool, len(objectKeys))
	var globalErr error
	for res := range d.client.RemoveObjectsWithResult(ctx, d.bucket, objs, minio.RemoveObjectsOptions{}) {
		if res.ObjectName == "" {
			if res.Err != nil {
				globalErr = res.Err
			}
			continue
		}
		confirmed[res.ObjectName] = true
		if res.Err != nil {
			failures[res.ObjectName] = res.Err
		}
	}
	for _, key := range objectKeys {
		if confirmed[key] && failures[key] == nil {
			continue
		}
		if failures[key] != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			failures[key] = err
		} else if globalErr != nil {
			failures[key] = globalErr
		} else {
			failures[key] = errors.New("storage: batch delete result missing")
		}
	}
	return failures
}

var (
	_ domain.StorageDriver = (*s3Driver)(nil)
	_ domain.BatchDeleter  = (*s3Driver)(nil)
)

// PublicURL 实现 domain.StorageDriver（自定义域名优先——域名含路径前缀由
// 配置方拼接；无域名按寻址风格拼：virtual-host=<bucket>.<host>/key、
// path=<endpoint>/<bucket>/key——B7 修正：virtual-host 配置下原恒 path 形态）。
func (d *s3Driver) PublicURL(objectKey string) string {
	if d.domain != "" {
		return strings.TrimSuffix(d.domain, "/") + "/" + objectKey
	}
	if d.lookup == minio.BucketLookupDNS {
		return d.scheme + "://" + d.bucket + "." + d.host + "/" + objectKey
	}
	return d.scheme + "://" + d.host + "/" + d.bucket + "/" + objectKey
}
