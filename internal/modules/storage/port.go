// port.go：api.UploadService 的模块侧实现（domain → api DTO 转换）。
package storage

import (
	"context"
	"strings"
	"time"

	"github.com/netyilei/netyadmin/internal/modules/storage/api"
	"github.com/netyilei/netyadmin/internal/modules/storage/application"
)

// uploadPort 实现 api.UploadService（注册名 storage.UploadService）。
type uploadPort struct{ svc *application.Service }

var _ api.UploadService = uploadPort{}

// Credentials 适配 Service.CredentialsFor：只回凭证 DTO（记录/配置实体不出域）。
func (p uploadPort) Credentials(ctx context.Context, req api.CredentialsRequest) (*api.Credentials, error) {
	cred, _, err := p.svc.CredentialsFor(ctx, req.ConfigID, req.FileName, req.MimeType,
		req.BusinessType, req.BusinessID, req.UploaderID, req.UploaderIP)
	if err != nil {
		return nil, err
	}
	return &api.Credentials{
		RecordID:  cred.RecordID,
		UploadURL: cred.UploadURL,
		ObjectKey: cred.ObjectKey,
		Secret:    cred.Secret,
		Headers:   cred.Headers,
		ExpiresAt: cred.ExpiresAt,
	}, nil
}

// downloadPort 实现 api.DownloadService（注册名 storage.DownloadService）。
type downloadPort struct{ svc *application.Service }

var _ api.DownloadService = downloadPort{}

// URL 适配 Service.DownloadURL：签名 GET URL + 规范化 key + 过期时刻。
func (p downloadPort) URL(ctx context.Context, objectKey string, ttl time.Duration) (api.DownloadURL, error) {
	g, err := p.svc.DownloadURL(ctx, objectKey, ttl)
	if err != nil {
		return api.DownloadURL{}, err
	}
	return api.DownloadURL{
		URL: g.URL, ObjectKey: strings.TrimSpace(objectKey), ExpiresAt: g.ExpiresAt,
	}, nil
}

// Complete 适配 Service.Complete：返回对象 key。
func (p uploadPort) Complete(ctx context.Context, recordID, secret string) (string, error) {
	rec, err := p.svc.Complete(ctx, recordID, secret)
	if err != nil {
		return "", err
	}
	return rec.ObjectKey, nil
}

// Put 适配 Service.Put：服务端小文件上传，返回稳定公开 URL。
func (p uploadPort) Put(ctx context.Context, req api.PutRequest) (api.PutResult, error) {
	res, err := p.svc.Put(ctx, application.PutRequest{
		FileName: req.FileName, MimeType: req.MimeType, Size: req.Size, Body: req.Body,
		BusinessType: req.BusinessType, BusinessID: req.BusinessID,
		UploaderID: req.UploaderID, UploaderIP: req.UploaderIP,
	})
	if err != nil {
		return api.PutResult{}, err
	}
	return api.PutResult{
		ObjectKey: res.ObjectKey, FileURL: res.FileURL, FileSize: res.FileSize, MimeType: res.MimeType,
	}, nil
}
