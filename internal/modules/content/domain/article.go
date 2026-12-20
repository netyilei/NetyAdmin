package domain

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// 文章状态（0=草稿 1=已发布 2=已隐藏；定时发布由 published_at > now 派生）。
const (
	ArticleStatusDraft     int16 = 0
	ArticleStatusPublished int16 = 1
	ArticleStatusHidden    int16 = 2
)

const (
	ArticleTitleMaxRunes   = 200
	ArticleSummaryMaxRunes = 500
	SummaryExcerptRunes    = 160
	CoverURLMaxLen         = 1024
)

var (
	ErrArticleNotFound           = errors.New("content: article not found")
	ErrArticleTitleInvalid       = errors.New("content: article title invalid")
	ErrArticleSummaryInvalid     = errors.New("content: article summary invalid")
	ErrArticleColorInvalid       = errors.New("content: article title color invalid")
	ErrArticleCoverInvalid       = errors.New("content: article cover url invalid")
	ErrArticleStateInvalid       = errors.New("content: article state invalid")
	ErrArticleVersionConflict    = errors.New("content: article version conflict")
	ErrArticleImageInvalid       = errors.New("content: article image invalid")
	ErrArticleStorageUnavailable = errors.New("content: image storage unavailable")
	ErrAuthorUnavailable         = errors.New("content: author profile unavailable")
)

// DefaultTitleColor 是标题默认颜色（近黑，与 Element Plus 主文本色一致）。
const DefaultTitleColor = "#303133"

// titleColorRE 同时供标题颜色与富文本文字颜色校验复用。
var titleColorRE = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// Article 是文章聚合根。
type Article struct {
	ID          string
	CategoryID  string // 空=未分类
	Title       string
	Summary     string
	ContentDoc  string // 校验后的 TipTap JSON 文档
	CoverURL    string
	TitleColor  string // #RRGGBB；默认 DefaultTitleColor（#303133）
	AuthorID    string
	AuthorName  string
	Status      int16
	PublishedAt *time.Time
	IsPinned    bool
	PinnedAt    *time.Time
	Version     int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CreatedBy   string
	UpdatedBy   string
	DeletedAt   *time.Time
}

// VisibleAt 判断客户端可见性：已发布、已到发布时间、未软删。
func (a *Article) VisibleAt(now time.Time) bool {
	return a.DeletedAt == nil && a.Status == ArticleStatusPublished &&
		a.PublishedAt != nil && !a.PublishedAt.After(now)
}

// Publish 置为已发布；published_at 为空则写 now（未来时间=定时发布）。
func (a *Article) Publish(now time.Time) {
	a.Status = ArticleStatusPublished
	if a.PublishedAt == nil {
		t := now.UTC()
		a.PublishedAt = &t
	}
	a.UpdatedAt = now.UTC()
}

// Unpublish 置为隐藏（保留 published_at）。
func (a *Article) Unpublish(now time.Time) {
	a.Status = ArticleStatusHidden
	a.UpdatedAt = now.UTC()
}

// Pin 置顶（幂等；pinned_at 为置顶时间，多个置顶按此倒序）。
func (a *Article) Pin(now time.Time) {
	if a.IsPinned && a.PinnedAt != nil {
		return
	}
	a.IsPinned = true
	t := now.UTC()
	a.PinnedAt = &t
	a.UpdatedAt = t
}

// Unpin 取消置顶。
func (a *Article) Unpin(now time.Time) {
	a.IsPinned = false
	a.PinnedAt = nil
	a.UpdatedAt = now.UTC()
}

// NormalizeTitle 去空白并校验长度。
func NormalizeTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(title); n < 1 || n > ArticleTitleMaxRunes {
		return "", ErrArticleTitleInvalid
	}
	return title, nil
}

// NormalizeSummary 去空白并校验长度。
func NormalizeSummary(raw string) (string, error) {
	summary := strings.TrimSpace(raw)
	if utf8.RuneCountInString(summary) > ArticleSummaryMaxRunes {
		return "", ErrArticleSummaryInvalid
	}
	return summary, nil
}

// NormalizeTitleColor 规范化标题颜色（空=默认近黑；否则 #RRGGBB 大写）。
func NormalizeTitleColor(raw string) (string, error) {
	color := strings.TrimSpace(raw)
	if color == "" {
		return DefaultTitleColor, nil
	}
	if !titleColorRE.MatchString(color) {
		return "", ErrArticleColorInvalid
	}
	return strings.ToUpper(color), nil
}

// NormalizeCoverURL 校验封面 URL（空或 http/https，≤1024）。
func NormalizeCoverURL(raw string) (string, error) {
	cover := strings.TrimSpace(raw)
	if cover == "" {
		return "", nil
	}
	if len(cover) > CoverURLMaxLen || !validHTTPURL(cover) {
		return "", ErrArticleCoverInvalid
	}
	return cover, nil
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}

// Excerpt 返回摘要：summary 优先，否则取正文纯文本前 160 字（读取期兜底，不落库）。
func (a *Article) Excerpt() string {
	if a.Summary != "" {
		return a.Summary
	}
	plain := PlainTextOfDoc(a.ContentDoc)
	rs := []rune(plain)
	if len(rs) > SummaryExcerptRunes {
		return string(rs[:SummaryExcerptRunes])
	}
	return plain
}

// ArticleImageError 携带图片校验失败原因（details）。
type ArticleImageError struct {
	Reason string
}

func (e *ArticleImageError) Error() string { return "content: image invalid: " + e.Reason }
func (e *ArticleImageError) Unwrap() error { return ErrArticleImageInvalid }

// NewArticleImageError 构造图片校验错误。
func NewArticleImageError(reason string) error {
	return &ArticleImageError{Reason: reason}
}
