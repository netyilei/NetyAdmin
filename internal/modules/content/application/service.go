// service.go：content 应用服务——分类树/文章生命周期/图片上传/公开只读。
package application

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/kernel/state/cache"
	"github.com/netyilei/netyadmin/internal/modules/content/api/keys"
	"github.com/netyilei/netyadmin/internal/modules/content/domain"
	identityapi "github.com/netyilei/netyadmin/internal/modules/identity/api"
	storageapi "github.com/netyilei/netyadmin/internal/modules/storage/api"
)

const (
	MaxImageBytes = 5 << 20 // 文章图片上限（封面/正文共用；需与前端提示一致）
	// 公开读共享缓存（class=shared → L2 Redis 多机共享；generation 失效）。
	publicCacheTTL         = 60 * time.Second
	publicCacheNegativeTTL = 30 * time.Second
)

var allowedImageMimes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true,
}

var (
	ErrNotReady        = errors.New("content: service not ready")
	ErrInvalidSort     = errors.New("content: invalid sort")
	ErrInvalidView     = errors.New("content: invalid view")
	ErrMediaMalformed  = errors.New("content: malformed image upload")
	ErrInvalidCacheKey = errors.New("content: invalid cache key")
)

// CategoryRepo 是分类持久化契约。
type CategoryRepo interface {
	ListAll(ctx context.Context) ([]*domain.Category, error)
	Get(ctx context.Context, id string) (*domain.Category, error)
	Create(ctx context.Context, c *domain.Category) error
	Update(ctx context.Context, c *domain.Category) error // 事务内 advisory lock + 环校验 + version 乐观锁
	Delete(ctx context.Context, id string) error          // 非空（子分类/文章）返回 *domain.CategoryNotEmptyError
	ArticleCounts(ctx context.Context) (map[string]int, error)
	DescendantIDs(ctx context.Context, rootID string) ([]string, error) // 含 root；不存在返回空
}

// ArticleListQuery 是后台列表查询（service 已完成过滤/排序校验）。
type ArticleListQuery struct {
	View        string   // all|draft|published|hidden|scheduled|trash
	CategoryIDs []string // 空=不过滤
	Keyword     string   // 已转义 LIKE 模式（不含 %）
	Pinned      *bool
	SortField   string // 空=默认 COALESCE(published_at, created_at) DESC
	SortDesc    bool
	Offset      int
	Limit       int
}

// ArticleRepo 是文章持久化契约。
type ArticleRepo interface {
	ListAdmin(ctx context.Context, q ArticleListQuery, now time.Time) ([]*domain.Article, int64, error)
	ListClient(ctx context.Context, categoryIDs []string, includeUncategorized bool, offset, limit int, now time.Time) ([]*domain.Article, int64, error)
	ContentDocs(ctx context.Context, ids []string) (map[string]string, error)
	Get(ctx context.Context, id string) (*domain.Article, error)        // 含软删行；调用方判 DeletedAt
	GetVisible(ctx context.Context, id string) (*domain.Article, error) // DB 时钟判定可见（多节点一致）
	Create(ctx context.Context, a *domain.Article) error
	Update(ctx context.Context, a *domain.Article) error // WHERE id AND version；冲突 ErrArticleVersionConflict
	Purge(ctx context.Context, id string) error
}

// CategoryInput 是分类创建/更新输入。
type CategoryInput struct {
	Name      string
	ParentID  string
	SortOrder int
	Status    int16 // 0=默认启用（仅创建）
	Version   int
}

// ArticleInput 是文章创建/更新输入（PUT 全量替换语义）。
type ArticleInput struct {
	Title       string
	Summary     string
	ContentDoc  string
	CategoryID  string
	CoverURL    string
	TitleColor  string
	PublishedAt *time.Time
	Version     int
}

type articleListResult struct {
	List  []*domain.Article `json:"list"`
	Total int64             `json:"total"`
}

// Service 是内容模块应用服务（stateless：状态全部在 PG/Redis/对象存储）。
type Service struct {
	categories CategoryRepo
	articles   ArticleRepo
	identity   identityapi.Identity
	uploader   storageapi.UploadService
	now        func() time.Time
	ulid       func() string

	cache         *cache.Store
	categoryTree  *cache.Entity[[]*domain.CategoryNode]
	articleList   *cache.Entity[articleListResult]
	articleDetail *cache.Entity[*domain.Article]
}

// New 构造（端口与 repo 在 Init/AttachDB 后注入）。
func New() *Service {
	return &Service{
		now:  time.Now,
		ulid: func() string { return primitives.NewULID(primitives.SystemClock{}) },
	}
}

// AttachRepos 注入仓储。
func (s *Service) AttachRepos(categories CategoryRepo, articles ArticleRepo) {
	s.categories, s.articles = categories, articles
}

// AttachPorts 注入跨模块端口（identity.Service / storage.UploadService）。
func (s *Service) AttachPorts(identity identityapi.Identity, uploader storageapi.UploadService) {
	s.identity, s.uploader = identity, uploader
}

// AttachCache 注入 Cache 平面（kernel.Cache）并注册公开读 shared 实体。
// class=shared：L2 Redis 多机共享、DB 真相源、generation 失效（跨节点 ≤1s 收敛）。
func (s *Service) AttachCache(store *cache.Store) error {
	if store == nil {
		return nil
	}
	catTree, err := cache.Register[[]*domain.CategoryNode](store, cache.EntityConfig[[]*domain.CategoryNode]{
		Name: keys.CacheEntityCategoryTree, Class: cache.ClassShared,
		Consistency: cache.ConsistencyEvent, Classification: cache.DataClassPublic,
		TTL: publicCacheTTL,
		Loader: func(ctx context.Context, _ string) ([]*domain.CategoryNode, bool, error) {
			v, err := s.listCategoriesDB(ctx, false, false)
			if err != nil {
				return nil, false, err
			}
			return v, true, nil
		},
	})
	if err != nil {
		return err
	}
	artList, err := cache.Register[articleListResult](store, cache.EntityConfig[articleListResult]{
		Name: keys.CacheEntityArticleList, Class: cache.ClassShared,
		Consistency: cache.ConsistencyEvent, Classification: cache.DataClassPublic,
		TTL: publicCacheTTL,
		Loader: func(ctx context.Context, key string) (articleListResult, bool, error) {
			catID, off, lim, ok := keys.ParseArticleListCacheKey(key)
			if !ok {
				return articleListResult{}, false, ErrInvalidCacheKey
			}
			list, total, err := s.listArticlesClientDB(ctx, catID, off, lim)
			if err != nil {
				return articleListResult{}, false, err
			}
			return articleListResult{List: list, Total: total}, true, nil
		},
	})
	if err != nil {
		return err
	}
	artDetail, err := cache.Register[*domain.Article](store, cache.EntityConfig[*domain.Article]{
		Name: keys.CacheEntityArticleDetail, Class: cache.ClassShared,
		Consistency: cache.ConsistencyEvent, Classification: cache.DataClassPublic,
		TTL: publicCacheTTL, NegativeTTL: publicCacheNegativeTTL,
		Loader: func(ctx context.Context, id string) (*domain.Article, bool, error) {
			a, err := s.getArticleClientDB(ctx, id)
			if errors.Is(err, domain.ErrArticleNotFound) {
				return nil, false, nil
			}
			if err != nil {
				return nil, false, err
			}
			return a, true, nil
		},
	})
	if err != nil {
		return err
	}
	s.cache, s.categoryTree, s.articleList, s.articleDetail = store, catTree, artList, artDetail
	return nil
}

func (s *Service) invalidate(ctx context.Context, names ...string) {
	if s.cache == nil {
		return
	}
	for _, name := range names {
		if err := s.cache.Invalidate(ctx, name); err != nil {
			slog.Warn("content: cache invalidate failed", "entity", name, "err", err)
		}
	}
}

func (s *Service) invalidateArticles(ctx context.Context) {
	s.invalidate(ctx, keys.CacheEntityArticleList, keys.CacheEntityArticleDetail)
}

func (s *Service) invalidateCategories(ctx context.Context) {
	// 分类树变更同时影响公开列表的子分类筛选结果。
	s.invalidate(ctx, keys.CacheEntityCategoryTree, keys.CacheEntityArticleList)
}

func (s *Service) ready() error {
	if s.categories == nil || s.articles == nil {
		return ErrNotReady
	}
	return nil
}

// —— 分类 ——

// ListCategories 返回分类树（管理端：直读 DB，含停用与文章数）。
func (s *Service) ListCategories(ctx context.Context, includeDisabled, withCounts bool) ([]*domain.CategoryNode, error) {
	return s.listCategoriesDB(ctx, includeDisabled, withCounts)
}

// ListCategoriesClient 返回公开分类树（shared 缓存；无缓存时直读 DB）。
func (s *Service) ListCategoriesClient(ctx context.Context) ([]*domain.CategoryNode, error) {
	if s.categoryTree == nil {
		return s.listCategoriesDB(ctx, false, false)
	}
	tree, _, err := s.categoryTree.GetOrLoad(ctx, keys.CacheKeyCategoryTree())
	if errors.Is(err, cache.ErrNotFound) {
		return []*domain.CategoryNode{}, nil
	}
	if err != nil {
		return nil, err
	}
	return tree, nil
}

func (s *Service) listCategoriesDB(ctx context.Context, includeDisabled, withCounts bool) ([]*domain.CategoryNode, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	cats, err := s.categories.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	var counts map[string]int
	if withCounts {
		counts, err = s.categories.ArticleCounts(ctx)
		if err != nil {
			return nil, err
		}
	}
	nodes := make(map[string]*domain.CategoryNode, len(cats))
	roots := make([]*domain.CategoryNode, 0)
	for _, c := range cats {
		node := &domain.CategoryNode{Category: *c, ArticleCount: counts[c.ID]}
		nodes[c.ID] = node
	}
	for _, c := range cats {
		node := nodes[c.ID]
		if c.ParentID != "" {
			if parent, ok := nodes[c.ParentID]; ok {
				parent.Children = append(parent.Children, node)
				continue
			}
		}
		roots = append(roots, node)
	}
	if includeDisabled {
		return roots, nil
	}
	return pruneDisabled(roots), nil
}

func pruneDisabled(nodes []*domain.CategoryNode) []*domain.CategoryNode {
	out := make([]*domain.CategoryNode, 0, len(nodes))
	for _, n := range nodes {
		if n.Status != domain.CategoryStatusEnabled {
			continue
		}
		n.Children = pruneDisabled(n.Children)
		out = append(out, n)
	}
	return out
}

// CreateCategory 创建分类。
func (s *Service) CreateCategory(ctx context.Context, actorID string, in CategoryInput) (*domain.Category, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if in.Status == 0 {
		in.Status = domain.CategoryStatusEnabled
	}
	if err := s.checkParentExists(ctx, strings.TrimSpace(in.ParentID)); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	c := &domain.Category{
		ID: s.ulid(), ParentID: strings.TrimSpace(in.ParentID), Name: in.Name,
		SortOrder: in.SortOrder, Status: in.Status, Version: 1,
		CreatedAt: now, UpdatedAt: now, CreatedBy: actorID, UpdatedBy: actorID,
	}
	if err := domain.ValidateCategory(c); err != nil {
		return nil, err
	}
	if err := s.categories.Create(ctx, c); err != nil {
		return nil, err
	}
	s.invalidateCategories(ctx)
	return c, nil
}

func (s *Service) checkParentExists(ctx context.Context, parentID string) error {
	if parentID == "" {
		return nil
	}
	if _, err := s.categories.Get(ctx, parentID); err != nil {
		if errors.Is(err, domain.ErrCategoryNotFound) {
			return domain.ErrCategoryParentNotFound
		}
		return err
	}
	return nil
}

// UpdateCategory 更新分类（乐观锁 + 事务内防环/父存在校验）。
func (s *Service) UpdateCategory(ctx context.Context, actorID, id string, in CategoryInput) (*domain.Category, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	c, err := s.categories.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Version != c.Version {
		return nil, domain.ErrCategoryVersionConflict
	}
	parentID := strings.TrimSpace(in.ParentID)
	if parentID == id {
		return nil, domain.ErrCategoryCycle
	}
	c.ParentID = parentID
	c.Name = in.Name
	c.SortOrder = in.SortOrder
	c.Status = in.Status
	c.UpdatedBy = actorID
	c.UpdatedAt = s.now().UTC()
	if err := domain.ValidateCategory(c); err != nil {
		return nil, err
	}
	if err := s.categories.Update(ctx, c); err != nil {
		return nil, err
	}
	c.Version++
	s.invalidateCategories(ctx)
	return c, nil
}

// DeleteCategory 删除空叶子分类。
func (s *Service) DeleteCategory(ctx context.Context, id string) error {
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.categories.Delete(ctx, id); err != nil {
		return err
	}
	s.invalidateCategories(ctx)
	return nil
}

// publicCategoryIDs 返回公开可见分类 ID 集：与公开分类树同口径（停用分类及其
// 子树已在建树时剪除）。公开文章面据此过滤，停用分类下的文章不可见。
func (s *Service) publicCategoryIDs(ctx context.Context) (map[string]bool, error) {
	tree, err := s.ListCategoriesClient(ctx)
	if err != nil {
		return nil, err
	}
	return collectCategoryIDs(tree, nil), nil
}

func collectCategoryIDs(nodes []*domain.CategoryNode, out map[string]bool) map[string]bool {
	if out == nil {
		out = map[string]bool{}
	}
	for _, n := range nodes {
		out[n.ID] = true
		collectCategoryIDs(n.Children, out)
	}
	return out
}

// subtreeIDs 后台列表的分类过滤：取分类及其全部子分类（含停用——后台不过滤
// 可见性）；不存在的分类=匹配空集。
func (s *Service) subtreeIDs(ctx context.Context, categoryID string) ([]string, error) {
	if categoryID == "" {
		return nil, nil
	}
	ids, err := s.categories.DescendantIDs(ctx, categoryID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []string{""}, nil
	}
	return ids, nil
}

// publicCategoryFilter 计算公开列表的分类过滤。指定分类时取其子树与可见集的交集
// （不存在或不可见=匹配空集，列表 200 空结果）；未指定时可见分类全部参与。
func (s *Service) publicCategoryFilter(ctx context.Context, categoryID string) (ids []string, includeUncategorized bool, err error) {
	visible, err := s.publicCategoryIDs(ctx)
	if err != nil {
		return nil, false, err
	}
	categoryID = strings.TrimSpace(categoryID)
	if categoryID == "" {
		ids := make([]string, 0, len(visible))
		for id := range visible {
			ids = append(ids, id)
		}
		return ids, true, nil
	}
	sub, err := s.categories.DescendantIDs(ctx, categoryID)
	if err != nil {
		return nil, false, err
	}
	ids = make([]string, 0, len(sub))
	for _, id := range sub {
		if visible[id] {
			ids = append(ids, id)
		}
	}
	return ids, false, nil
}

// —— 文章（管理端） ——

// ListArticlesAdmin 后台列表（默认按文章时间倒序；置顶不影响后台排序）。
func (s *Service) ListArticlesAdmin(ctx context.Context, view, categoryID, keyword string, pinned *bool, sort string, offset, limit int) ([]*domain.Article, int64, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	switch view {
	case "", "all":
		view = "all"
	case "draft", "published", "hidden", "scheduled", "trash":
	default:
		return nil, 0, ErrInvalidView
	}
	ids, err := s.subtreeIDs(ctx, strings.TrimSpace(categoryID))
	if err != nil {
		return nil, 0, err
	}
	q := ArticleListQuery{
		View: view, CategoryIDs: ids, Keyword: primitives.EscapeLike(strings.TrimSpace(keyword)),
		Pinned: pinned, Offset: offset, Limit: limit,
	}
	if sort != "" {
		field, desc, err := primitives.ParseSort(sort, []string{"created_at", "published_at", "updated_at"})
		if err != nil {
			return nil, 0, ErrInvalidSort
		}
		q.SortField, q.SortDesc = field, desc
	}
	return s.articles.ListAdmin(ctx, q, s.now().UTC())
}

// GetArticleAdmin 后台详情（软删不可见）。
func (s *Service) GetArticleAdmin(ctx context.Context, id string) (*domain.Article, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	a, err := s.articles.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.DeletedAt != nil {
		return nil, domain.ErrArticleNotFound
	}
	return a, nil
}

// CreateArticle 创建草稿（发布人取当前管理员快照）。
func (s *Service) CreateArticle(ctx context.Context, actorID string, in ArticleInput) (*domain.Article, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	authorName, err := s.authorName(ctx, actorID)
	if err != nil {
		return nil, err
	}
	normalized, err := s.normalizeArticleInput(ctx, in)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	a := &domain.Article{
		ID: s.ulid(), CategoryID: normalized.categoryID, Title: normalized.title,
		Summary: normalized.summary, ContentDoc: normalized.doc, CoverURL: normalized.coverURL,
		TitleColor: normalized.titleColor, AuthorID: actorID, AuthorName: authorName,
		Status: domain.ArticleStatusDraft, PublishedAt: normalized.publishedAt,
		Version: 1, CreatedAt: now, UpdatedAt: now, CreatedBy: actorID, UpdatedBy: actorID,
	}
	if err := s.articles.Create(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

// UpdateArticle 全量更新（乐观锁；不修改状态/发布人/置顶）。
func (s *Service) UpdateArticle(ctx context.Context, actorID, id string, in ArticleInput) (*domain.Article, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	a, err := s.getActiveArticle(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Version <= 0 || in.Version != a.Version {
		return nil, domain.ErrArticleVersionConflict
	}
	normalized, err := s.normalizeArticleInput(ctx, in)
	if err != nil {
		return nil, err
	}
	if a.Status != domain.ArticleStatusDraft && normalized.publishedAt == nil {
		return nil, domain.ErrArticleStateInvalid
	}
	a.CategoryID = normalized.categoryID
	a.Title = normalized.title
	a.Summary = normalized.summary
	a.ContentDoc = normalized.doc
	a.CoverURL = normalized.coverURL
	a.TitleColor = normalized.titleColor
	a.PublishedAt = normalized.publishedAt
	a.UpdatedBy = actorID
	a.UpdatedAt = s.now().UTC()
	if err := s.articles.Update(ctx, a); err != nil {
		return nil, err
	}
	a.Version++
	s.invalidateArticles(ctx)
	return a, nil
}

type normalizedArticle struct {
	title, summary, doc, categoryID, coverURL, titleColor string
	publishedAt                                           *time.Time
}

func (s *Service) normalizeArticleInput(ctx context.Context, in ArticleInput) (*normalizedArticle, error) {
	title, err := domain.NormalizeTitle(in.Title)
	if err != nil {
		return nil, err
	}
	summary, err := domain.NormalizeSummary(in.Summary)
	if err != nil {
		return nil, err
	}
	doc, _, _, err := domain.NormalizeRichDoc(in.ContentDoc)
	if err != nil {
		return nil, err
	}
	titleColor, err := domain.NormalizeTitleColor(in.TitleColor)
	if err != nil {
		return nil, err
	}
	coverURL, err := domain.NormalizeCoverURL(in.CoverURL)
	if err != nil {
		return nil, err
	}
	categoryID := strings.TrimSpace(in.CategoryID)
	if categoryID != "" {
		if _, err := s.categories.Get(ctx, categoryID); err != nil {
			return nil, err
		}
	}
	var publishedAt *time.Time
	if in.PublishedAt != nil {
		t := in.PublishedAt.UTC()
		publishedAt = &t
	}
	return &normalizedArticle{
		title: title, summary: summary, doc: doc, categoryID: categoryID,
		coverURL: coverURL, titleColor: titleColor, publishedAt: publishedAt,
	}, nil
}

// PublishArticle 发布/显示（幂等；published_at 为空则写当前时间）。
func (s *Service) PublishArticle(ctx context.Context, actorID, id string) (*domain.Article, error) {
	a, err := s.getActiveArticle(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.Status == domain.ArticleStatusPublished && a.PublishedAt != nil {
		return a, nil
	}
	a.Publish(s.now().UTC())
	return s.persistArticleUpdate(ctx, a, actorID)
}

// UnpublishArticle 下线/隐藏（草稿不可下线；已隐藏幂等）。
func (s *Service) UnpublishArticle(ctx context.Context, actorID, id string) (*domain.Article, error) {
	a, err := s.getActiveArticle(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.Status == domain.ArticleStatusDraft {
		return nil, domain.ErrArticleStateInvalid
	}
	if a.Status == domain.ArticleStatusHidden {
		return a, nil
	}
	a.Unpublish(s.now().UTC())
	return s.persistArticleUpdate(ctx, a, actorID)
}

// PinArticle 置顶（幂等）。
func (s *Service) PinArticle(ctx context.Context, actorID, id string) (*domain.Article, error) {
	a, err := s.getActiveArticle(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.IsPinned && a.PinnedAt != nil {
		return a, nil
	}
	a.Pin(s.now().UTC())
	return s.persistArticleUpdate(ctx, a, actorID)
}

// UnpinArticle 取消置顶。
func (s *Service) UnpinArticle(ctx context.Context, actorID, id string) (*domain.Article, error) {
	a, err := s.getActiveArticle(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.IsPinned && a.PinnedAt == nil {
		return a, nil
	}
	a.Unpin(s.now().UTC())
	return s.persistArticleUpdate(ctx, a, actorID)
}

// DeleteArticle 移入回收站（软删）。
func (s *Service) DeleteArticle(ctx context.Context, actorID, id string) error {
	a, err := s.getActiveArticle(ctx, id)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	a.DeletedAt = &now
	a.UpdatedBy = actorID
	a.UpdatedAt = now
	_, err = s.persistArticleUpdate(ctx, a, actorID)
	return err
}

// RestoreArticle 从回收站恢复（未删除则幂等返回）。
func (s *Service) RestoreArticle(ctx context.Context, actorID, id string) (*domain.Article, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	a, err := s.articles.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.DeletedAt == nil {
		return a, nil
	}
	a.DeletedAt = nil
	return s.persistArticleUpdate(ctx, a, actorID)
}

// PurgeArticle 彻底删除（仅回收站内文章）。
func (s *Service) PurgeArticle(ctx context.Context, id string) error {
	if err := s.ready(); err != nil {
		return err
	}
	a, err := s.articles.Get(ctx, id)
	if err != nil {
		return err
	}
	if a.DeletedAt == nil {
		return domain.ErrArticleStateInvalid
	}
	if err := s.articles.Purge(ctx, id); err != nil {
		return err
	}
	s.invalidateArticles(ctx)
	return nil
}

func (s *Service) getActiveArticle(ctx context.Context, id string) (*domain.Article, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	a, err := s.articles.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.DeletedAt != nil {
		return nil, domain.ErrArticleNotFound
	}
	return a, nil
}

func (s *Service) persistArticleUpdate(ctx context.Context, a *domain.Article, actorID string) (*domain.Article, error) {
	a.UpdatedBy = actorID
	a.UpdatedAt = s.now().UTC()
	if err := s.articles.Update(ctx, a); err != nil {
		return nil, err
	}
	a.Version++
	s.invalidateArticles(ctx)
	return a, nil
}

func (s *Service) authorName(ctx context.Context, actorID string) (string, error) {
	if s.identity == nil {
		return "", domain.ErrAuthorUnavailable
	}
	p, err := s.identity.Profile(ctx, actorID)
	if err != nil {
		return "", fmt.Errorf("%w: %v", domain.ErrAuthorUnavailable, err)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(p.Username)
	}
	if name == "" {
		name = actorID
	}
	return name, nil
}

// —— 客户端公开只读 ——

// ListArticlesClient 只返回可见文章（已发布 + 到发布时间 + 未删；置顶优先）。
// 公开读走 shared 缓存（L2 Redis 共享）；无缓存时直读 DB。仅对有效分类走缓存：
// 未知/停用分类直接空结果（任意 category_id 参数不能制造缓存键；审计 #41）。
func (s *Service) ListArticlesClient(ctx context.Context, categoryID string, offset, limit int) ([]*domain.Article, int64, error) {
	catRaw := strings.TrimSpace(categoryID)
	if catRaw != "" {
		ids, include, err := s.publicCategoryFilter(ctx, catRaw)
		if err != nil {
			return nil, 0, err
		}
		if len(ids) == 0 && !include {
			return []*domain.Article{}, 0, nil
		}
	}
	if s.articleList == nil {
		return s.listArticlesClientDB(ctx, catRaw, offset, limit)
	}
	key := keys.CacheKeyArticleList(catRaw, offset, limit)
	res, _, err := s.articleList.GetOrLoad(ctx, key)
	if err != nil {
		return nil, 0, err
	}
	return res.List, res.Total, nil
}

func (s *Service) listArticlesClientDB(ctx context.Context, categoryID string, offset, limit int) ([]*domain.Article, int64, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	ids, includeUncategorized, err := s.publicCategoryFilter(ctx, categoryID)
	if err != nil {
		return nil, 0, err
	}
	list, total, err := s.articles.ListClient(ctx, ids, includeUncategorized, offset, limit, s.now().UTC())
	if err != nil {
		return nil, 0, err
	}
	if err := s.fillExcerpts(ctx, list); err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// fillExcerpts 公开列表的简介兜底：summary 为空时取正文纯文本前 160 字（与详情的
// Excerpt 同口径，读取期不落库）。列表投影不带正文，仅为空简介的行补取正文，
// 结果写回 summary 后清空正文（缓存值不含正文）。
func (s *Service) fillExcerpts(ctx context.Context, rows []*domain.Article) error {
	missing := make([]string, 0, 2)
	for _, a := range rows {
		if a.Summary == "" {
			missing = append(missing, a.ID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	docs, err := s.articles.ContentDocs(ctx, missing)
	if err != nil {
		return err
	}
	for _, a := range rows {
		if a.Summary == "" {
			a.ContentDoc = docs[a.ID]
			a.Summary = a.Excerpt()
			a.ContentDoc = ""
		}
	}
	return nil
}

// GetArticleClient 客户端详情（不可见一律 ErrArticleNotFound；负缓存 30s）。
// 公开读走 shared 缓存（L2 Redis 共享）；可见性以 DB 时钟为准。
func (s *Service) GetArticleClient(ctx context.Context, id string) (*domain.Article, error) {
	if s.articleDetail == nil {
		return s.getArticleClientDB(ctx, id)
	}
	a, _, err := s.articleDetail.GetOrLoad(ctx, keys.CacheKeyArticleDetail(id))
	if errors.Is(err, cache.ErrNotFound) {
		return nil, domain.ErrArticleNotFound
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Service) getArticleClientDB(ctx context.Context, id string) (*domain.Article, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	a, err := s.articles.GetVisible(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.CategoryID != "" {
		visible, err := s.publicCategoryIDs(ctx)
		if err != nil {
			return nil, err
		}
		if !visible[a.CategoryID] {
			return nil, domain.ErrArticleNotFound // 停用分类下的文章对公开面不可见
		}
	}
	return a, nil
}

// —— 图片上传 ——

func normalizeImageMIME(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", domain.NewArticleImageError("missing_type")
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", domain.NewArticleImageError("unsupported_type")
	}
	mt = strings.ToLower(mt)
	if !allowedImageMimes[mt] {
		return "", domain.NewArticleImageError("unsupported_type")
	}
	return mt, nil
}

// UploadImage 校验图片（≤5MB、jpeg/png/webp/gif、声明 MIME 与文件头双校验、禁 SVG）后走 storage.Put。
func (s *Service) UploadImage(ctx context.Context, actorID, actorIP, fileName, declaredMIME string, r io.Reader) (string, error) {
	if s.uploader == nil {
		return "", domain.ErrArticleStorageUnavailable
	}
	declared, err := normalizeImageMIME(declaredMIME)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(r, MaxImageBytes+1))
	if err != nil {
		return "", ErrMediaMalformed
	}
	if len(b) == 0 {
		return "", domain.NewArticleImageError("empty")
	}
	if len(b) > MaxImageBytes {
		return "", domain.NewArticleImageError("too_large")
	}
	ct := http.DetectContentType(b)
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		ct = mt
	}
	ct = strings.ToLower(ct)
	if !allowedImageMimes[ct] {
		return "", domain.NewArticleImageError("unsupported_type")
	}
	if declared != ct {
		return "", domain.NewArticleImageError("mime_mismatch")
	}
	res, err := s.uploader.Put(ctx, storageapi.PutRequest{
		FileName: fileName, MimeType: ct, Size: int64(len(b)), Body: bytes.NewReader(b),
		BusinessType: "content_image", UploaderID: actorID, UploaderIP: actorIP,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %v", domain.ErrArticleStorageUnavailable, err)
	}
	return res.FileURL, nil
}
