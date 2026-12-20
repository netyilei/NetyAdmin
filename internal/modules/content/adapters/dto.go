// dto.go：content 接入层 DTO 与错误映射（domain → API 投影；不泄露内部字段）。
package adapters

import (
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	contentapp "github.com/netyilei/netyadmin/internal/modules/content/application"
	"github.com/netyilei/netyadmin/internal/modules/content/domain"
)

type categoryDTO struct {
	ID           string        `json:"id"`
	ParentID     string        `json:"parent_id"`
	Name         string        `json:"name"`
	SortOrder    int           `json:"sort_order"`
	Status       int16         `json:"status"`
	Version      int           `json:"version"`
	ArticleCount int           `json:"article_count,omitempty"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
	CreatedBy    string        `json:"created_by,omitempty"`
	UpdatedBy    string        `json:"updated_by,omitempty"`
	Children     []categoryDTO `json:"children,omitempty"`
}

func categoryDTOOf(c *domain.Category, count int, children []categoryDTO) categoryDTO {
	return categoryDTO{
		ID: c.ID, ParentID: c.ParentID, Name: c.Name, SortOrder: c.SortOrder,
		Status: c.Status, Version: c.Version, ArticleCount: count,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, CreatedBy: c.CreatedBy, UpdatedBy: c.UpdatedBy,
		Children: children,
	}
}

func categoryTreeDTO(nodes []*domain.CategoryNode) []categoryDTO {
	out := make([]categoryDTO, 0, len(nodes))
	for _, n := range nodes {
		children := categoryTreeDTO(n.Children)
		out = append(out, categoryDTOOf(&n.Category, n.ArticleCount, children))
	}
	return out
}

// publicCategoryDTO 是公开分类投影（不暴露 status/version/操作人等内部字段）。
type publicCategoryDTO struct {
	ID        string              `json:"id"`
	ParentID  string              `json:"parent_id"`
	Name      string              `json:"name"`
	SortOrder int                 `json:"sort_order"`
	Children  []publicCategoryDTO `json:"children,omitempty"`
}

func publicCategoryTreeDTO(nodes []*domain.CategoryNode) []publicCategoryDTO {
	out := make([]publicCategoryDTO, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, publicCategoryDTO{
			ID: n.ID, ParentID: n.ParentID, Name: n.Name, SortOrder: n.SortOrder,
			Children: publicCategoryTreeDTO(n.Children),
		})
	}
	return out
}

type articleDTO struct {
	ID          string          `json:"id"`
	CategoryID  string          `json:"category_id"`
	Title       string          `json:"title"`
	Summary     string          `json:"summary"`
	Content     json.RawMessage `json:"content,omitempty" swaggertype:"object"`
	ContentHTML string          `json:"content_html,omitempty"`
	CoverURL    string          `json:"cover_url"`
	TitleColor  string          `json:"title_color"`
	AuthorID    string          `json:"author_id,omitempty"`
	AuthorName  string          `json:"author_name"`
	Status      int16           `json:"status"`
	PublishedAt *time.Time      `json:"published_at"`
	IsPinned    bool            `json:"is_pinned"`
	PinnedAt    *time.Time      `json:"pinned_at"`
	Version     int             `json:"version"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	CreatedBy   string          `json:"created_by,omitempty"`
	UpdatedBy   string          `json:"updated_by,omitempty"`
	DeletedAt   *time.Time      `json:"deleted_at,omitempty"`
}

func articleAdminDTO(a *domain.Article, withContent bool) articleDTO {
	d := articleBaseDTO(a)
	d.Summary = a.Summary
	d.AuthorID = a.AuthorID
	d.CreatedBy = a.CreatedBy
	d.UpdatedBy = a.UpdatedBy
	d.DeletedAt = a.DeletedAt
	if withContent {
		d.Content = rawDoc(a.ContentDoc)
	}
	return d
}

func articleClientDTO(a *domain.Article, withContent bool) articleDTO {
	d := articleBaseDTO(a)
	d.Summary = a.Excerpt()
	if withContent {
		_, html, _, err := domain.NormalizeRichDoc(a.ContentDoc)
		if err != nil {
			// 已落库文档理论上必过白名单；异常数据 fail-closed 返回空正文并留日志。
			slog.Warn("content: render stored rich doc failed", "article_id", a.ID, "err", err)
		} else {
			d.ContentHTML = html
		}
	}
	return d
}

func articleBaseDTO(a *domain.Article) articleDTO {
	titleColor := a.TitleColor
	if titleColor == "" {
		titleColor = domain.DefaultTitleColor // 兼容历史空值行
	}
	return articleDTO{
		ID: a.ID, CategoryID: a.CategoryID, Title: a.Title, CoverURL: a.CoverURL,
		TitleColor: titleColor, AuthorName: a.AuthorName, Status: a.Status,
		PublishedAt: a.PublishedAt, IsPinned: a.IsPinned, PinnedAt: a.PinnedAt,
		Version: a.Version, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

func rawDoc(doc string) json.RawMessage {
	if doc == "" {
		return json.RawMessage(`{"type":"doc","content":[]}`)
	}
	return json.RawMessage(doc)
}

func articleDTOs(list []*domain.Article, client, withContent bool) []articleDTO {
	out := make([]articleDTO, 0, len(list))
	for _, a := range list {
		if client {
			out = append(out, articleClientDTO(a, withContent))
		} else {
			out = append(out, articleAdminDTO(a, withContent))
		}
	}
	return out
}

// mapContentError 领域哨兵 → 业务状态码（adapters 唯一映射点）。
func mapContentError(err error) error {
	var imgErr *domain.ArticleImageError
	if errors.As(err, &imgErr) {
		return errorx.New(errorx.CodeContentImageInvalid, "reason", imgErr.Reason)
	}
	var notEmpty *domain.CategoryNotEmptyError
	if errors.As(err, &notEmpty) {
		return errorx.New(errorx.CodeContentCategoryNotEmpty,
			"children", notEmpty.Children, "articles", notEmpty.Articles)
	}
	switch {
	case errors.Is(err, domain.ErrCategoryNotFound), errors.Is(err, domain.ErrArticleNotFound):
		return errorx.New(errorx.CodeNotFound)
	case errors.Is(err, domain.ErrCategoryParentNotFound):
		return errorx.New(errorx.CodeValidationFailed, "reason", "category_parent_not_found")
	case errors.Is(err, domain.ErrCategoryCycle):
		return errorx.New(errorx.CodeContentCategoryCycle)
	case errors.Is(err, domain.ErrCategoryVersionConflict), errors.Is(err, domain.ErrArticleVersionConflict):
		return errorx.New(errorx.CodeOptimisticLock)
	case errors.Is(err, domain.ErrArticleStateInvalid):
		return errorx.New(errorx.CodeConflict)
	case errors.Is(err, domain.ErrCategoryNameInvalid), errors.Is(err, domain.ErrCategoryStatusInvalid),
		errors.Is(err, domain.ErrArticleTitleInvalid), errors.Is(err, domain.ErrArticleSummaryInvalid),
		errors.Is(err, domain.ErrArticleColorInvalid), errors.Is(err, domain.ErrArticleCoverInvalid),
		errors.Is(err, domain.ErrRichDocInvalid):
		return errorx.New(errorx.CodeValidationFailed, "reason", "invalid_field")
	case errors.Is(err, domain.ErrArticleStorageUnavailable), errors.Is(err, domain.ErrAuthorUnavailable),
		errors.Is(err, contentapp.ErrNotReady):
		return errorx.New(errorx.CodeUnavailable)
	case errors.Is(err, contentapp.ErrInvalidSort), errors.Is(err, contentapp.ErrInvalidView),
		errors.Is(err, contentapp.ErrMediaMalformed):
		return errorx.New(errorx.CodeInvalidParams)
	}
	return err
}
