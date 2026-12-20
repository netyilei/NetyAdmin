// service.go：存储服务——配置管理/凭证签发/complete 回调/
// 过期清理 Job。驱动=每配置一 S3 实例（惰性构造+缓存）；凭证 HMAC=SHA256
// (record.ID + objectKey + 盐)——complete 校验防伪造。盐 env 注入（bootstrap）。
package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/modules/storage/domain"
)

// DefaultCredentialsTTL 等默认基线（config 可覆盖——G1-08 具名）。
const (
	DefaultCredentialsTTL  = 15 * time.Minute
	DefaultCleanupInterval = 10 * time.Minute
	DefaultCompleteGrace   = 5 * time.Minute
	// DefaultDownloadTTL 是下载 URL 默认有效期（配置 storage.download_ttl_seconds
	// 可调，同时作为请求 expires_in 的上限——默认 ≤5m）。
	DefaultDownloadTTL = 5 * time.Minute
	// MinDownloadTTL 是下载 URL 最短有效期（过短=客户端来不及下载）。
	MinDownloadTTL = 30 * time.Second
	// maxObjectKeyLen 是下载 key 长度上限（配置卫生面；S3 key 上限 1024）。
	maxObjectKeyLen = 1024
	// cleanupDeleteConcurrency 过期清理并发上限（S3 批量/单删 IO 受限；候选
	// 最多 500 条，受控并发避免无限打满连接）。
	cleanupDeleteConcurrency = 4
	// cleanupBatchSize 单次批量删除 key 数（S3 MultiDelete 上限 1000；分块
	// 并行避免单批过大且单配置多批可并行）。
	cleanupBatchSize = 100
	// cleanupRestoreTimeout 删除失败补偿回滚 expired→pending 的独立超时。
	cleanupRestoreTimeout = 5 * time.Second
	// mimeSniffBytes 是 complete 文件头嗅探读取上限（http.DetectContentType 规范）。
	mimeSniffBytes = 512
	// defaultUploadMime 是请求未带 MIME 时的缺省上传类型。
	defaultUploadMime = "application/octet-stream"
)

// Config 是存储模块参数（config.storage）。
type Config struct {
	CredentialsTTL  time.Duration // 凭证有效期（默认 15min）
	CleanupInterval time.Duration // 清理 Job 间隔（默认 10min）
	CompleteGrace   time.Duration // complete 宽限（默认 5min）
	HMACSalt        string        // complete 防伪盐（env Secret——bootstrap 注入）
	// DownloadTTL 是下载 URL 默认值与上限（storage.download_ttl_seconds；默认 5m）。
	DownloadTTL time.Duration
	// DownloadPrefixes 是下载 key 前缀白名单（storage.download_prefixes；
	// 空=不限——业务授权由调用方决定，见 DownloadURL 注释）。
	DownloadPrefixes []string
}

// RepoPair 聚合 repo（AttachDB 注入）。
type RepoPair struct {
	Configs StorageConfigRepo
	Records UploadRecordRepo
}

// StorageConfigRepo 是配置持久化契约。
type StorageConfigRepo interface {
	Create(ctx context.Context, c *domain.StorageConfig) error
	Update(ctx context.Context, c *domain.StorageConfig) error
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (*domain.StorageConfig, error)
	GetDefault(ctx context.Context) (*domain.StorageConfig, error)
	SetDefault(ctx context.Context, id string) error
	List(ctx context.Context, offset, limit int) ([]*domain.StorageConfig, int, error)
}

// UploadRecordRepo 是上传记录持久化契约。
type UploadRecordRepo interface {
	Create(ctx context.Context, r *domain.UploadRecord) error
	Get(ctx context.Context, id string) (*domain.UploadRecord, error)
	GetByObjectKey(ctx context.Context, objectKey string) (*domain.UploadRecord, error)
	MarkCompleted(ctx context.Context, id, fileURL string, fileSize int64, mimeType string, completedAt time.Time) (bool, error) // CAS：pending→completed
	ExpireCandidates(ctx context.Context, before time.Time) ([]*domain.UploadRecord, error)                                      // 过期 pending 候选
	ExpireOne(ctx context.Context, id string) error                                                                              // CAS pending→expired（cleanup 删除前抢占；失败=他方已完成/已过期）
	RestorePending(ctx context.Context, id string) error                                                                         // 删除对象失败时补偿 expired→pending
	List(ctx context.Context, offset, limit int) ([]*domain.UploadRecord, int, error)
}

// 领域哨兵（repo 层转译——adapters mapStorageError 消费）。
var (
	ErrConfigNotFound    = domain.ErrConfigNotFound
	ErrRecordNotFound    = domain.ErrRecordNotFound
	ErrSecretMismatch    = domain.ErrSecretMismatch
	ErrAlreadyCompleted  = domain.ErrAlreadyCompleted
	ErrNoDefaultConfig   = errors.New("storage: no default config")
	ErrConfigDisabled    = errors.New("storage: config disabled") // 默认配置被禁用/删除——区别于「无默认」（C3）
	ErrExpiredWindow     = errors.New("storage: complete window expired")
	ErrHMACNotConfigured = errors.New("storage: hmac salt not configured") // 盐空=complete 防伪失效——fail-closed（联测审计 A1）
	ErrConfigConflict    = domain.ErrConfigConflict
)

// driverCacheTTL 是驱动缓存兜底过期（配置变更经 Bus 广播失效为主；广播丢失
// 时 TTL 兜底——跨节点陈旧上界，审计 #9）。
const driverCacheTTL = 5 * time.Minute

// driverEntry 是驱动缓存条目（驱动 + 装载时刻——TTL 判定）。
type driverEntry struct {
	driver domain.StorageDriver
	at     time.Time
}

// Service 是存储服务（配置/凭证/complete/清理）。
type Service struct {
	cfg      Config
	hmacSalt string
	repo     *RepoPair
	logger   *slog.Logger
	now      func() time.Time
	ulid     func() string
	mu       sync.Mutex
	drivers  map[string]driverEntry // configID → 驱动实例（惰性构造+缓存+TTL）

	// onConfigChanged 是配置写路径变更回调（组合根接线：Bus DomainBroadcast
	// 失效各节点驱动缓存；可 nil）。
	onConfigChanged func(context.Context)
}

// New 创建（hmacSalt=complete 防伪盐 env 注入——空=complete 全拒 fail-closed）。
func New(cfg Config, hmacSalt string, logger *slog.Logger) *Service {
	if cfg.CredentialsTTL <= 0 {
		cfg.CredentialsTTL = DefaultCredentialsTTL
	}
	if cfg.CleanupInterval <= 0 {
		cfg.CleanupInterval = DefaultCleanupInterval
	}
	if cfg.CompleteGrace <= 0 {
		cfg.CompleteGrace = DefaultCompleteGrace
	}
	if cfg.DownloadTTL <= 0 {
		cfg.DownloadTTL = DefaultDownloadTTL
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		cfg: cfg, hmacSalt: hmacSalt, logger: logger,
		drivers: map[string]driverEntry{},
		now:     time.Now,
		ulid:    func() string { return primitives.NewULID(primitives.SystemClock{}) },
	}
}

// SetConfigChanged 注入配置变更回调（组合根接线：发布 Bus 广播——跨节点驱动
// 缓存失效）。装配期调用一次。
func (s *Service) SetConfigChanged(fn func(context.Context)) { s.onConfigChanged = fn }

// notifyConfigChanged 配置写路径 commit 后通知（回调缺失/失败仅降级为 TTL 兜底）。
func (s *Service) notifyConfigChanged(ctx context.Context) {
	if s.onConfigChanged != nil {
		s.onConfigChanged(context.WithoutCancel(ctx))
	}
}

// InvalidateDriverCache 清空进程内驱动缓存（Bus 订阅回调面：任节点配置变更
// 广播后各节点调用；本地写路径亦按 ID 精确失效）。
func (s *Service) InvalidateDriverCache() {
	s.mu.Lock()
	clear(s.drivers)
	s.mu.Unlock()
}

// Attach 注入 repo（DB 连接后——模块契约）。
func (s *Service) Attach(repo *RepoPair) { s.repo = repo }

func (s *Service) repoOK() error {
	if s.repo == nil {
		return errors.New("storage: repo not attached")
	}
	return nil
}

// —— 配置——

// CreateConfig 创建配置（provider/PathPrefix 校验；is_default=true 先清后设）。
func (s *Service) CreateConfig(ctx context.Context, c *domain.StorageConfig) error {
	if err := s.repoOK(); err != nil {
		return err
	}
	if !c.Provider.Valid() {
		return domain.ErrProviderInvalid
	}
	if !c.BucketLookup.Valid() {
		return domain.ErrBucketLookupInvalid
	}
	if err := domain.ValidatePathPrefix(c.PathPrefix); err != nil {
		return err
	}
	if c.Status == 0 {
		c.Status = domain.ConfigStatusEnabled
	} else if !domain.ValidConfigStatus(c.Status) {
		return domain.ErrConfigStatusInvalid
	}
	if c.IsDefault && c.Status != domain.ConfigStatusEnabled {
		return ErrConfigDisabled // 默认配置必须是启用态（禁用配置不得设默认——审计 #8）
	}
	c.ID = s.ulid()
	now := s.now()
	c.CreatedAt, c.UpdatedAt = now, now
	if err := s.repo.Configs.Create(ctx, c); err != nil {
		return err
	}
	// 先建行后设默认（顺序修正：SetDefault 先于 Create=行不存在 404）
	if c.IsDefault {
		if err := s.repo.Configs.SetDefault(ctx, c.ID); err != nil {
			return err
		}
	}
	s.notifyConfigChanged(ctx)
	return nil
}

// UpdateConfig 更新配置（provider/PathPrefix 校验；驱动缓存失效——下次使用重建）。
func (s *Service) UpdateConfig(ctx context.Context, c *domain.StorageConfig) error {
	if err := s.repoOK(); err != nil {
		return err
	}
	if !c.Provider.Valid() {
		return domain.ErrProviderInvalid
	}
	if !c.BucketLookup.Valid() {
		return domain.ErrBucketLookupInvalid
	}
	if err := domain.ValidatePathPrefix(c.PathPrefix); err != nil {
		return err
	}
	if c.Status != 0 && !domain.ValidConfigStatus(c.Status) {
		return domain.ErrConfigStatusInvalid
	}
	cur, err := s.repo.Configs.Get(ctx, c.ID)
	if err != nil {
		return err
	}
	if c.Status == 0 {
		c.Status = cur.Status
		c.CreatedAt = cur.CreatedAt
	}
	// 禁用当前默认配置即拒绝：默认配置必须是启用态（否则 GetDefault 失配=
	// 全站上传 503）。
	if cur.IsDefault && c.Status != domain.ConfigStatusEnabled {
		return ErrConfigDisabled
	}
	c.UpdatedAt = s.now()
	if err := s.repo.Configs.Update(ctx, c); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.drivers, c.ID)
	s.mu.Unlock()
	s.notifyConfigChanged(ctx)
	return nil
}

// DeleteConfig 删除配置（驱动缓存失效）。
func (s *Service) DeleteConfig(ctx context.Context, id string) error {
	if err := s.repoOK(); err != nil {
		return err
	}
	if err := s.repo.Configs.Delete(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.drivers, id)
	s.mu.Unlock()
	s.notifyConfigChanged(ctx)
	return nil
}

// SetDefault 设默认（目标必须是启用配置——repo 事务内校验并返 ErrConfigDisabled）。
func (s *Service) SetDefault(ctx context.Context, id string) error {
	if err := s.repoOK(); err != nil {
		return err
	}
	return s.repo.Configs.SetDefault(ctx, id)
}

// ListConfigs 配置列表。
func (s *Service) ListConfigs(ctx context.Context, offset, limit int) ([]*domain.StorageConfig, int, error) {
	if err := s.repoOK(); err != nil {
		return nil, 0, err
	}
	return s.repo.Configs.List(ctx, offset, limit)
}

// —— 凭证/complete——

// CredentialsFor 为目标配置签发直传凭证（objectKey=prefix/ULID——fileName
// 不参与 key 防路径穿越；secret=HMAC(record.ID|objectKey)——complete 校验）。
func (s *Service) CredentialsFor(ctx context.Context, configID, fileName, mimeType, businessType, businessID, uploaderID, uploaderIP string) (*domain.Credentials, *domain.UploadRecord, error) {
	if err := s.repoOK(); err != nil {
		return nil, nil, err
	}
	cfg, err := s.resolveConfig(ctx, configID)
	if err != nil {
		return nil, nil, err
	}
	if s.hmacSalt == "" {
		// 盐空=HMAC 防伪退化（伪造 secret 可过 complete）——签发面直接拒绝
		// fail-closed（联测审计 A1：env 未接线时盐恒空，防伪为假绿）。
		return nil, nil, ErrHMACNotConfigured
	}
	mimeType, err = normalizeMIME(mimeType)
	if err != nil {
		return nil, nil, err
	}
	if cfg.AllowedTypes != "" && !typeAllowed(cfg.AllowedTypes, mimeType) {
		return nil, nil, fmt.Errorf("%w: mime %q not allowed", domain.ErrFileTypeNotAllowed, mimeType)
	}
	driver, err := s.driverForConfigID(ctx, cfg.ID)
	if err != nil {
		return nil, nil, err
	}
	id := s.ulid()
	objectKey := s.objectKeyFor(cfg, id)
	presigned, err := driver.PresignPut(ctx, objectKey, mimeType, s.cfg.CredentialsTTL)
	if err != nil {
		return nil, nil, err
	}
	secret := s.hmacFor(id, objectKey)
	rec := &domain.UploadRecord{
		ID: id, ConfigID: cfg.ID, ObjectKey: objectKey, FileName: fileName,
		MimeType: mimeType, BusinessType: businessType, BusinessID: businessID,
		Secret: secret, Status: domain.RecordPending, UploaderID: uploaderID,
		UploaderIP: uploaderIP, CreatedAt: s.now(),
	}
	if err := s.repo.Records.Create(ctx, rec); err != nil {
		return nil, nil, err
	}
	return &domain.Credentials{
		RecordID: rec.ID, UploadURL: presigned.URL, ObjectKey: objectKey,
		Secret: secret, Headers: presigned.Headers, ExpiresAt: presigned.ExpiresAt,
	}, rec, nil
}

// Complete 完成回调（HMAC 校验 + CAS pending→completed——防重放/防双写；
// 宽限窗口=TTL+Grace，超窗拒绝）。
func (s *Service) Complete(ctx context.Context, recordID, secret string) (*domain.UploadRecord, error) {
	if err := s.repoOK(); err != nil {
		return nil, err
	}
	rec, err := s.repo.Records.Get(ctx, recordID)
	if err != nil {
		return nil, err
	}
	if rec.Status != domain.RecordPending {
		return nil, ErrAlreadyCompleted
	}
	if !s.verifyHMAC(rec.ID, rec.ObjectKey, secret) {
		return nil, ErrSecretMismatch
	}
	if s.now().Sub(rec.CreatedAt) > s.cfg.CredentialsTTL+s.cfg.CompleteGrace {
		return nil, ErrExpiredWindow
	}
	cfg, err := s.resolveConfig(ctx, rec.ConfigID)
	if err != nil {
		return nil, err
	}
	driver, err := s.driverForConfigID(ctx, rec.ConfigID)
	if err != nil {
		return nil, err
	}
	meta, exists, err := driver.Stat(ctx, rec.ObjectKey)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, domain.ErrObjectNotFound
	}
	if cfg.MaxFileSize > 0 && meta.Size > cfg.MaxFileSize {
		return nil, fmt.Errorf("%w: size %d > max %d", domain.ErrFileTooLarge, meta.Size, cfg.MaxFileSize)
	}
	detectedMime := rec.MimeType
	if cfg.AllowedTypes != "" {
		prefix, err := driver.ReadPrefix(ctx, rec.ObjectKey, mimeSniffBytes)
		if err != nil {
			return nil, err
		}
		detectedMime = sniffMIME(prefix)
		if !typeAllowed(cfg.AllowedTypes, detectedMime) {
			return nil, fmt.Errorf("%w: detected %q", domain.ErrFileTypeNotAllowed, detectedMime)
		}
	}
	fileURL := driver.PublicURL(rec.ObjectKey)
	now := s.now()
	ok, err := s.repo.Records.MarkCompleted(ctx, rec.ID, fileURL, meta.Size, detectedMime, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrAlreadyCompleted
	}
	rec.Status, rec.FileURL, rec.CompletedAt = domain.RecordCompleted, fileURL, &now
	rec.FileSize, rec.MimeType = meta.Size, detectedMime
	return rec, nil
}

// DownloadURL 签发对象下载 URL（presigned GET；免公开读桶）。
//
// 校验链：key 非空/≤1024/无控制字符且不以 "/" 开头 → 配置前缀白名单
// （DownloadPrefixes 空=不限）→ 对象存在性（Stat；presign 本身不校验存在）。
// `ttl`: 0=默认 DownloadTTL；请求值夹在 [MinDownloadTTL, DownloadTTL]——
// 配置值即上限（默认 5m）。业务归属/授权不在此层（Port 消费方按自身模型
// 判定；client 端点只能走 DownloadURLForUploader 的上传者归属校验）。
func (s *Service) DownloadURL(ctx context.Context, objectKey string, ttl time.Duration) (*domain.PresignedGet, error) {
	if err := s.repoOK(); err != nil {
		return nil, err
	}
	key, err := validateObjectKey(objectKey)
	if err != nil {
		return nil, err
	}
	if !s.downloadAllowed(key) {
		return nil, domain.ErrObjectKeyNotAllowed
	}
	cfg, err := s.resolveConfig(ctx, "")
	if err != nil {
		return nil, err
	}
	return s.presignDownload(ctx, cfg.ID, key, ttl)
}

// DownloadURLForUploader 是 client 端点下载入口（D4：上传者归属 fail-closed）。
// 只有同一 uploader 且已完成 complete 的上传记录才能签发下载 URL；业务侧
// 服务端分发走 DownloadService（DownloadURL），不经过上传者归属面。
func (s *Service) DownloadURLForUploader(ctx context.Context, objectKey, uploaderID string, ttl time.Duration) (*domain.PresignedGet, error) {
	if err := s.repoOK(); err != nil {
		return nil, err
	}
	key, err := validateObjectKey(objectKey)
	if err != nil {
		return nil, err
	}
	if !s.downloadAllowed(key) {
		return nil, domain.ErrObjectKeyNotAllowed
	}
	if uploaderID == "" {
		return nil, domain.ErrDownloadForbidden
	}
	rec, err := s.repo.Records.GetByObjectKey(ctx, key)
	if err != nil {
		if errors.Is(err, ErrRecordNotFound) {
			return nil, domain.ErrDownloadForbidden
		}
		return nil, err
	}
	if rec.UploaderID != uploaderID || rec.Status != domain.RecordCompleted {
		return nil, domain.ErrDownloadForbidden
	}
	if _, err := s.resolveConfig(ctx, rec.ConfigID); err != nil {
		return nil, err
	}
	return s.presignDownload(ctx, rec.ConfigID, key, ttl)
}

// presignDownload 按配置签发下载 URL（已校验 key/归属/前缀）。
func (s *Service) presignDownload(ctx context.Context, configID, key string, ttl time.Duration) (*domain.PresignedGet, error) {
	d, err := s.driverForConfigID(ctx, configID)
	if err != nil {
		return nil, err
	}
	_, exists, err := d.Stat(ctx, key)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, domain.ErrObjectNotFound
	}
	g, err := d.PresignGet(ctx, key, s.effectiveDownloadTTL(ttl))
	if err != nil {
		return nil, err
	}
	return &g, nil
}

// validateObjectKey 校验下载 key（S3 key 字面语义：不作路径归一，仅卫生面）。
func validateObjectKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > maxObjectKeyLen || strings.HasPrefix(key, "/") {
		return "", domain.ErrObjectKeyInvalid
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f { // 控制字符（头/日志注入面）
			return "", domain.ErrObjectKeyInvalid
		}
	}
	return key, nil
}

// downloadAllowed 前缀白名单判定（空=不限）。
func (s *Service) downloadAllowed(key string) bool {
	if len(s.cfg.DownloadPrefixes) == 0 {
		return true
	}
	for _, prefix := range s.cfg.DownloadPrefixes {
		if prefix != "" && strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// effectiveDownloadTTL 夹取请求有效期（0=默认；[MinDownloadTTL, 配置上限]）。
func (s *Service) effectiveDownloadTTL(req time.Duration) time.Duration {
	maxTTL := s.cfg.DownloadTTL
	if maxTTL <= 0 {
		maxTTL = DefaultDownloadTTL
	}
	switch {
	case req <= 0:
		return maxTTL
	case req < MinDownloadTTL:
		return MinDownloadTTL
	case req > maxTTL:
		return maxTTL
	default:
		return req
	}
}

// resolveConfig 取目标配置（configID 空=默认；禁用/删除细分 ErrConfigDisabled
// ——C3 语义修正：不再与「无默认」混报）。
func (s *Service) resolveConfig(ctx context.Context, configID string) (*domain.StorageConfig, error) {
	if configID != "" {
		cfg, err := s.repo.Configs.Get(ctx, configID)
		if err != nil {
			return nil, err
		}
		if cfg.Status != 1 {
			return nil, ErrConfigDisabled
		}
		return cfg, nil
	}
	cfg, err := s.repo.Configs.GetDefault(ctx)
	if err != nil {
		return nil, err
	}
	// GetDefault 只返回启用行（SetDefault 只允许启用配置 + 禁用默认配置被拒
	// ——此处不再有不可达的 status 复判分支）。
	return cfg, nil
}

// driverForConfigID 惰性构造并缓存驱动（mu 保护 map；配置读取在锁内——
// 防与 UpdateConfig/DeleteConfig 的删除交错把旧配置驱动写回缓存）。
// 缓存条目带 TTL（driverCacheTTL——广播丢失时的兜底失效上界）。
func (s *Service) driverForConfigID(ctx context.Context, configID string) (domain.StorageDriver, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.drivers[configID]; ok && s.now().Sub(e.at) < driverCacheTTL {
		return e.driver, nil
	}
	cfg, err := s.repo.Configs.Get(ctx, configID)
	if err != nil {
		return nil, err
	}
	d, err := newS3Driver(*cfg)
	if err != nil {
		return nil, err
	}
	s.drivers[configID] = driverEntry{driver: d, at: s.now()}
	return d, nil
}

// hmacFor/verifyHMAC：凭证 HMAC（SHA256——盐 env 注入；防伪造 complete）。
func (s *Service) hmacFor(recordID, objectKey string) string {
	mac := hmac.New(sha256.New, []byte(s.hmacSalt))
	fmt.Fprintf(mac, "%s|%s", recordID, objectKey)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// verifyHMAC 盐空恒 false（无盐=无法验证=拒绝——complete 面 fail-closed）。
func (s *Service) verifyHMAC(recordID, objectKey, secret string) bool {
	if s.hmacSalt == "" {
		return false
	}
	want := s.hmacFor(recordID, objectKey)
	return hmac.Equal([]byte(want), []byte(secret))
}

// objectKey 拼接（路径前缀 + ULID——fileName 不参与 key 防路径穿越）。
func (s *Service) objectKeyFor(cfg *domain.StorageConfig, id string) string {
	if cfg.PathPrefix != "" {
		return strings.Trim(cfg.PathPrefix, "/") + "/" + id
	}
	return id
}

// CleanupExpired 过期 pending 清理（cleanup Job/手动端点消费）：
// ①候选窗口=TTL+Grace（与 complete 窗口一致——B2：原 TTL 提前清扫会击穿
// 合法 complete 窗口误报 409）；②先删对象再置 expired（B3：原实现只改状态，
// S3 孤儿对象永不删除）；驱动不可用（配置已删/构造失败）时跳过对象删除、
// 仅置态推进（对象残留由桶生命周期兜底——注释声明边界）；③ctx 取消/超时
// 即中止并返回已处理数+错误（scheduler 60s 超时/停机面——禁吞取消假成功）。
func (s *Service) CleanupExpired(ctx context.Context) (int64, error) {
	if err := s.repoOK(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	before := s.now().Add(-(s.cfg.CredentialsTTL + s.cfg.CompleteGrace))
	cands, err := s.repo.Records.ExpireCandidates(ctx, before)
	if err != nil {
		return 0, err
	}
	n := &atomic.Int64{}
	// 按配置分组：支持 BatchDeleter 的驱动（S3）分块 MultiDelete；其余驱动
	// 退回逐对象删除。两组均受 cleanupDeleteConcurrency 并发上限约束。
	byConfig := make(map[string][]*domain.UploadRecord)
	configOrder := make([]string, 0)
	for _, rec := range cands {
		if _, ok := byConfig[rec.ConfigID]; !ok {
			configOrder = append(configOrder, rec.ConfigID)
		}
		byConfig[rec.ConfigID] = append(byConfig[rec.ConfigID], rec)
	}
	type cleanupJob struct {
		records   []*domain.UploadRecord
		driver    domain.StorageDriver
		driverErr error
		batch     bool
	}
	jobs := make([]cleanupJob, 0, len(cands))
	for _, cfgID := range configOrder {
		recs := byConfig[cfgID]
		d, derr := s.driverForConfigID(ctx, cfgID)
		if derr != nil {
			jobs = append(jobs, cleanupJob{records: recs, driverErr: derr})
			continue
		}
		if _, ok := d.(domain.BatchDeleter); ok && len(recs) > 1 {
			for start := 0; start < len(recs); start += cleanupBatchSize {
				end := start + cleanupBatchSize
				if end > len(recs) {
					end = len(recs)
				}
				jobs = append(jobs, cleanupJob{records: recs[start:end], driver: d, batch: true})
			}
			continue
		}
		for _, rec := range recs {
			jobs = append(jobs, cleanupJob{records: []*domain.UploadRecord{rec}, driver: d})
		}
	}

	sem := make(chan struct{}, cleanupDeleteConcurrency)
	var wg sync.WaitGroup
	interrupted := func(err error) (int64, error) {
		wg.Wait()
		return n.Load(), fmt.Errorf("storage: cleanup interrupted after %d expired: %w", n.Load(), err)
	}
	for _, job := range jobs {
		if cerr := ctx.Err(); cerr != nil {
			return interrupted(cerr)
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return interrupted(ctx.Err())
		}
		wg.Add(1)
		go func(job cleanupJob) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					s.logger.Error("storage: cleanup job panic", "panic", fmt.Sprint(r))
				}
			}()
			s.runCleanupJob(ctx, job.records, job.driver, job.driverErr, job.batch, n)
		}(job)
	}
	wg.Wait()
	if cerr := ctx.Err(); cerr != nil {
		return n.Load(), fmt.Errorf("storage: cleanup interrupted after %d expired: %w", n.Load(), cerr)
	}
	return n.Load(), nil
}

// runCleanupJob 执行一组候选的删除+置态（批量驱动一次 MultiDelete，否则单删）。
// 置态顺序：先 CAS pending→expired 抢占，再删对象——防 cleanup 与 Complete 竞态
// 把已完成记录的对象删掉；删除失败/取消时补偿回 pending（下轮重扫）。
func (s *Service) runCleanupJob(ctx context.Context, recs []*domain.UploadRecord,
	d domain.StorageDriver, driverErr error, batch bool, n *atomic.Int64) {

	if ctx.Err() != nil {
		return
	}
	if driverErr != nil {
		for _, rec := range recs {
			if ctx.Err() != nil {
				return
			}
			s.logger.Warn("storage: cleanup driver unavailable, expire without delete",
				"record", rec.ID, "config", rec.ConfigID, "err", driverErr)
			s.expireCleanupRecord(ctx, rec, n)
		}
		return
	}
	if batch {
		bd, ok := d.(domain.BatchDeleter)
		if !ok {
			return
		}
		claimed := make([]*domain.UploadRecord, 0, len(recs))
		for _, rec := range recs {
			if ctx.Err() != nil {
				break
			}
			if expErr := s.repo.Records.ExpireOne(ctx, rec.ID); expErr != nil {
				s.logger.Warn("storage: cleanup expire claim failed, skip delete", "record", rec.ID, "err", expErr)
				continue
			}
			claimed = append(claimed, rec)
		}
		if len(claimed) == 0 {
			return
		}
		if ctx.Err() != nil {
			for _, rec := range claimed {
				s.restoreCleanupPending(ctx, rec)
			}
			return
		}
		keys := make([]string, len(claimed))
		for i, rec := range claimed {
			keys[i] = rec.ObjectKey
		}
		failures := bd.DeleteBatch(ctx, keys)
		for _, rec := range claimed {
			if delErr := failures[rec.ObjectKey]; delErr != nil {
				s.logger.Warn("storage: cleanup delete object failed, restore pending", "record", rec.ID,
					"object", rec.ObjectKey, "err", delErr)
				s.restoreCleanupPending(ctx, rec)
				continue
			}
			n.Add(1)
		}
		return
	}
	for _, rec := range recs {
		if ctx.Err() != nil {
			return
		}
		if expErr := s.repo.Records.ExpireOne(ctx, rec.ID); expErr != nil {
			s.logger.Warn("storage: cleanup expire claim failed, skip delete", "record", rec.ID, "err", expErr)
			continue
		}
		if delErr := d.Delete(ctx, rec.ObjectKey); delErr != nil {
			s.logger.Warn("storage: cleanup delete object failed, restore pending", "record", rec.ID,
				"object", rec.ObjectKey, "err", delErr)
			s.restoreCleanupPending(ctx, rec)
			continue
		}
		n.Add(1)
	}
}

func (s *Service) expireCleanupRecord(ctx context.Context, rec *domain.UploadRecord, n *atomic.Int64) {
	if ctx.Err() != nil {
		return
	}
	if expErr := s.repo.Records.ExpireOne(ctx, rec.ID); expErr != nil {
		s.logger.Warn("storage: cleanup expire failed", "record", rec.ID, "err", expErr)
		return
	}
	n.Add(1)
}

// restoreCleanupPending 删除失败/取消后的补偿回滚（独立短超时，父 ctx 取消
// 也要恢复 pending；否则无对象却被置 expired）。
func (s *Service) restoreCleanupPending(ctx context.Context, rec *domain.UploadRecord) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupRestoreTimeout)
	defer cancel()
	if rerr := s.repo.Records.RestorePending(rctx, rec.ID); rerr != nil {
		s.logger.Warn("storage: cleanup restore pending failed", "record", rec.ID, "err", rerr)
	}
}

// ListRecords 上传记录列表（管理端）。
func (s *Service) ListRecords(ctx context.Context, offset, limit int) ([]*domain.UploadRecord, int, error) {
	if err := s.repoOK(); err != nil {
		return nil, 0, err
	}
	return s.repo.Records.List(ctx, offset, limit)
}

// normalizeMIME 规范化请求 MIME（去参数、小写；空缺省 octet-stream）。
func normalizeMIME(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultUploadMime, nil
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil || mt == "" {
		return "", fmt.Errorf("%w: %q", domain.ErrMimeTypeInvalid, raw)
	}
	return strings.ToLower(mt), nil
}

// sniffMIME 从对象文件头嗅探 MIME（不信任客户端声明类型）。
func sniffMIME(prefix []byte) string {
	mt, _, _ := mime.ParseMediaType(http.DetectContentType(prefix))
	return strings.ToLower(mt)
}

// typeAllowed MIME 白名单判定（大小写归一；支持 image/* 与 */* 通配）。
func typeAllowed(allowed, mimeType string) bool {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	for _, a := range strings.Split(allowed, ",") {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if a == "*/*" || a == mimeType {
			return true
		}
		if strings.HasSuffix(a, "/*") && strings.HasPrefix(mimeType, strings.TrimSuffix(a, "*")) {
			return true
		}
	}
	return false
}
