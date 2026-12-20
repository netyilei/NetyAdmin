// put.go：服务端小文件上传（content 封面/正文图消费）。
package application

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/netyilei/netyadmin/internal/modules/storage/domain"
)

// PutRequest 是服务端上传请求（Body 大小必须与 Size 一致——调用方负责限流读取）。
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

// PutResult 是服务端上传结果（URL 为驱动 PublicURL 稳定地址）。
type PutResult struct {
	ObjectKey string
	FileURL   string
	FileSize  int64
	MimeType  string
}

// Put 写对象并落 completed 上传记录（默认存储配置；校验 size/MIME 白名单）。
func (s *Service) Put(ctx context.Context, req PutRequest) (*PutResult, error) {
	if err := s.repoOK(); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Size <= 0 {
		return nil, domain.ErrFileSizeInvalid
	}
	cfg, err := s.resolveConfig(ctx, "")
	if err != nil {
		return nil, err
	}
	mimeType, err := normalizeMIME(req.MimeType)
	if err != nil {
		return nil, err
	}
	if cfg.AllowedTypes != "" && !typeAllowed(cfg.AllowedTypes, mimeType) {
		return nil, fmt.Errorf("%w: mime %q not allowed", domain.ErrFileTypeNotAllowed, mimeType)
	}
	if cfg.MaxFileSize > 0 && req.Size > cfg.MaxFileSize {
		return nil, fmt.Errorf("%w: size %d > max %d", domain.ErrFileTooLarge, req.Size, cfg.MaxFileSize)
	}
	driver, err := s.driverForConfigID(ctx, cfg.ID)
	if err != nil {
		return nil, err
	}
	id := s.ulid()
	objectKey := s.objectKeyFor(cfg, id)
	if err := driver.PutObject(ctx, objectKey, mimeType, req.Body, req.Size); err != nil {
		return nil, err
	}
	fileURL := driver.PublicURL(objectKey)
	now := s.now()
	rec := &domain.UploadRecord{
		ID: id, ConfigID: cfg.ID, ObjectKey: objectKey, FileName: strings.TrimSpace(req.FileName),
		FileSize: req.Size, MimeType: mimeType, BusinessType: req.BusinessType, BusinessID: req.BusinessID,
		Status: domain.RecordCompleted, FileURL: fileURL, UploaderID: req.UploaderID,
		UploaderIP: req.UploaderIP, CreatedAt: now, CompletedAt: &now,
	}
	if err := s.repo.Records.Create(ctx, rec); err != nil {
		// 对象已写成功但台账落库失败：尽力回删，避免静默孤儿对象。
		if derr := driver.Delete(ctx, objectKey); derr != nil {
			s.logger.Warn("storage: put rollback delete failed", "object_key", objectKey, "err", derr)
		}
		return nil, err
	}
	return &PutResult{ObjectKey: objectKey, FileURL: fileURL, FileSize: req.Size, MimeType: mimeType}, nil
}
