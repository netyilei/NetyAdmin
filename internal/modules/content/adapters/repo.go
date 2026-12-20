// repo.go：content 持久化（PG——分类树/文章/软删/乐观锁）。
package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/modules/content/application"
	"github.com/netyilei/netyadmin/internal/modules/content/domain"
)

const categoryCols = `id, COALESCE(parent_id,''), name, sort_order, status, version,
	created_at, updated_at, created_by, updated_by`

const articleCols = `id, COALESCE(category_id,''), title, summary, content_doc, cover_url, title_color,
	author_id, author_name, status, published_at, is_pinned, pinned_at, version,
	created_at, updated_at, created_by, updated_by, deleted_at`

// articleListCols 是列表投影（不带正文，减少 DB IO/缓存体积；正文仅详情读取）。
const articleListCols = `id, COALESCE(category_id,''), title, summary, '' AS content_doc, cover_url, title_color,
	author_id, author_name, status, published_at, is_pinned, pinned_at, version,
	created_at, updated_at, created_by, updated_by, deleted_at`

// CategoryRepo 实现 application.CategoryRepo（PG）。
type CategoryRepo struct{ pool *database.Pool }

// NewCategoryRepo 创建分类仓储。
func NewCategoryRepo(pool *database.Pool) *CategoryRepo { return &CategoryRepo{pool: pool} }

// ArticleRepo 实现 application.ArticleRepo（PG）。
type ArticleRepo struct{ pool *database.Pool }

// NewArticleRepo 创建文章仓储。
func NewArticleRepo(pool *database.Pool) *ArticleRepo { return &ArticleRepo{pool: pool} }

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func isForeignKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func scanCategory(row interface{ Scan(...any) error }) (*domain.Category, error) {
	var c domain.Category
	if err := row.Scan(&c.ID, &c.ParentID, &c.Name, &c.SortOrder, &c.Status, &c.Version,
		&c.CreatedAt, &c.UpdatedAt, &c.CreatedBy, &c.UpdatedBy); err != nil {
		return nil, err
	}
	return &c, nil
}

func scanArticle(row interface{ Scan(...any) error }) (*domain.Article, error) {
	var a domain.Article
	var publishedAt, pinnedAt, deletedAt sql.NullTime
	if err := row.Scan(&a.ID, &a.CategoryID, &a.Title, &a.Summary, &a.ContentDoc,
		&a.CoverURL, &a.TitleColor, &a.AuthorID, &a.AuthorName, &a.Status,
		&publishedAt, &a.IsPinned, &pinnedAt, &a.Version,
		&a.CreatedAt, &a.UpdatedAt, &a.CreatedBy, &a.UpdatedBy, &deletedAt); err != nil {
		return nil, err
	}
	a.PublishedAt = nullTimePtr(publishedAt)
	a.PinnedAt = nullTimePtr(pinnedAt)
	a.DeletedAt = nullTimePtr(deletedAt)
	return &a, nil
}

func nullTimePtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

// —— 分类仓储 ——

// ListAll 实现 application.CategoryRepo（sort_order ASC, id ASC）。
func (r *CategoryRepo) ListAll(ctx context.Context) ([]*domain.Category, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+categoryCols+` FROM content_categories ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("content: list categories: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.Category, 0)
	for rows.Next() {
		c, err := scanCategory(rows)
		if err != nil {
			return nil, fmt.Errorf("content: scan category: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Get 实现 application.CategoryRepo。
func (r *CategoryRepo) Get(ctx context.Context, id string) (*domain.Category, error) {
	c, err := scanCategory(r.pool.QueryRow(ctx, `SELECT `+categoryCols+` FROM content_categories WHERE id=$1`, id))
	if err != nil {
		if isNoRows(err) {
			return nil, domain.ErrCategoryNotFound
		}
		return nil, fmt.Errorf("content: get category: %w", err)
	}
	return c, nil
}

// Create 实现 application.CategoryRepo（FK 冲突=父不存在）。
func (r *CategoryRepo) Create(ctx context.Context, c *domain.Category) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO content_categories
		(id, parent_id, name, sort_order, status, version, created_at, updated_at, created_by, updated_by)
		VALUES ($1, NULLIF($2,''), $3, $4, $5, $6, $7, $8, $9, $10)`,
		c.ID, c.ParentID, c.Name, c.SortOrder, c.Status, c.Version,
		c.CreatedAt, c.UpdatedAt, c.CreatedBy, c.UpdatedBy)
	if isForeignKey(err) {
		return domain.ErrCategoryParentNotFound
	}
	if err != nil {
		return fmt.Errorf("content: create category: %w", err)
	}
	return nil
}

// Update 实现 application.CategoryRepo（事务 + advisory lock + 后代校验 + version 乐观锁）。
func (r *CategoryRepo) Update(ctx context.Context, c *domain.Category) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("content: begin category update: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback after commit is no-op
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, domain.CategoryTreeLockKey()); err != nil {
		return fmt.Errorf("content: lock category tree: %w", err)
	}
	if c.ParentID != "" {
		if c.ParentID == c.ID {
			return domain.ErrCategoryCycle
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM content_categories WHERE id=$1)`, c.ParentID).Scan(&exists); err != nil {
			return fmt.Errorf("content: check category parent: %w", err)
		}
		if !exists {
			return domain.ErrCategoryParentNotFound
		}
		var cycle bool
		if err := tx.QueryRow(ctx, `WITH RECURSIVE descendants AS (
			SELECT id FROM content_categories WHERE id=$1
			UNION ALL
			SELECT ch.id FROM content_categories ch JOIN descendants d ON ch.parent_id=d.id
		) SELECT EXISTS(SELECT 1 FROM descendants WHERE id=$2)`, c.ID, c.ParentID).Scan(&cycle); err != nil {
			return fmt.Errorf("content: check category cycle: %w", err)
		}
		if cycle {
			return domain.ErrCategoryCycle
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE content_categories SET parent_id=NULLIF($2,''), name=$3,
		sort_order=$4, status=$5, updated_at=$6, updated_by=$7, version=version+1
		WHERE id=$1 AND version=$8`,
		c.ID, c.ParentID, c.Name, c.SortOrder, c.Status, c.UpdatedAt, c.UpdatedBy, c.Version)
	if err != nil {
		if isForeignKey(err) {
			return domain.ErrCategoryParentNotFound
		}
		return fmt.Errorf("content: update category: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM content_categories WHERE id=$1)`, c.ID).Scan(&exists); err != nil {
			return fmt.Errorf("content: check category exists: %w", err)
		}
		if !exists {
			return domain.ErrCategoryNotFound
		}
		return domain.ErrCategoryVersionConflict
	}
	return tx.Commit(ctx)
}

// Delete 实现 application.CategoryRepo（仅允许空叶子；子分类/文章计数阻止删除）。
func (r *CategoryRepo) Delete(ctx context.Context, id string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("content: begin category delete: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, domain.CategoryTreeLockKey()); err != nil {
		return fmt.Errorf("content: lock category tree: %w", err)
	}
	var children, articles int
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM content_categories WHERE parent_id=$1),
		(SELECT count(*) FROM content_articles WHERE category_id=$1)`, id).Scan(&children, &articles); err != nil {
		return fmt.Errorf("content: count category refs: %w", err)
	}
	if children > 0 || articles > 0 {
		return &domain.CategoryNotEmptyError{Children: children, Articles: articles}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM content_categories WHERE id=$1`, id)
	if err != nil {
		if isForeignKey(err) {
			return &domain.CategoryNotEmptyError{}
		}
		return fmt.Errorf("content: delete category: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrCategoryNotFound
	}
	return tx.Commit(ctx)
}

// ArticleCounts 实现 application.CategoryRepo（直接归属文章数，含回收站——与删除保护同口径）。
func (r *CategoryRepo) ArticleCounts(ctx context.Context) (map[string]int, error) {
	rows, err := r.pool.Query(ctx, `SELECT category_id, count(*) FROM content_articles
		WHERE category_id IS NOT NULL GROUP BY category_id`)
	if err != nil {
		return nil, fmt.Errorf("content: count category articles: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("content: scan category count: %w", err)
		}
		out[id] = n
	}
	return out, rows.Err()
}

// DescendantIDs 实现 application.CategoryRepo（递归 CTE，含 root）。
func (r *CategoryRepo) DescendantIDs(ctx context.Context, rootID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `WITH RECURSIVE descendants AS (
		SELECT id FROM content_categories WHERE id=$1
		UNION ALL
		SELECT c.id FROM content_categories c JOIN descendants d ON c.parent_id=d.id
	) SELECT id FROM descendants`, rootID)
	if err != nil {
		return nil, fmt.Errorf("content: descendant ids: %w", err)
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("content: scan descendant id: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// —— 文章仓储 ——

// Get 实现 application.ArticleRepo（含软删行）。
func (r *ArticleRepo) Get(ctx context.Context, id string) (*domain.Article, error) {
	a, err := scanArticle(r.pool.QueryRow(ctx, `SELECT `+articleCols+` FROM content_articles WHERE id=$1`, id))
	if err != nil {
		if isNoRows(err) {
			return nil, domain.ErrArticleNotFound
		}
		return nil, fmt.Errorf("content: get article: %w", err)
	}
	return a, nil
}

// GetVisible 实现 application.ArticleRepo：公开详情可见性以 DB 时钟为准（跨节点一致）。
func (r *ArticleRepo) GetVisible(ctx context.Context, id string) (*domain.Article, error) {
	a, err := scanArticle(r.pool.QueryRow(ctx, `SELECT `+articleCols+` FROM content_articles
		WHERE id=$1 AND deleted_at IS NULL AND status=1 AND published_at IS NOT NULL AND published_at <= now()`, id))
	if err != nil {
		if isNoRows(err) {
			return nil, domain.ErrArticleNotFound
		}
		return nil, fmt.Errorf("content: get visible article: %w", err)
	}
	return a, nil
}

// Create 实现 application.ArticleRepo。
func (r *ArticleRepo) Create(ctx context.Context, a *domain.Article) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO content_articles
		(id, category_id, title, summary, content_doc, cover_url, title_color,
		 author_id, author_name, status, published_at, is_pinned, pinned_at, version,
		 created_at, updated_at, created_by, updated_by, deleted_at)
		VALUES ($1, NULLIF($2,''), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)`,
		a.ID, a.CategoryID, a.Title, a.Summary, a.ContentDoc, a.CoverURL, a.TitleColor,
		a.AuthorID, a.AuthorName, a.Status, a.PublishedAt, a.IsPinned, a.PinnedAt, a.Version,
		a.CreatedAt, a.UpdatedAt, a.CreatedBy, a.UpdatedBy, a.DeletedAt)
	if isForeignKey(err) {
		return domain.ErrCategoryNotFound
	}
	if err != nil {
		return fmt.Errorf("content: create article: %w", err)
	}
	return nil
}

// Update 实现 application.ArticleRepo（version 乐观锁；成功后 version+1）。
func (r *ArticleRepo) Update(ctx context.Context, a *domain.Article) error {
	tag, err := r.pool.Exec(ctx, `UPDATE content_articles SET
		category_id=NULLIF($2,''), title=$3, summary=$4, content_doc=$5, cover_url=$6,
		title_color=$7, author_id=$8, author_name=$9, status=$10, published_at=$11,
		is_pinned=$12, pinned_at=$13, updated_at=$14, updated_by=$15, deleted_at=$16,
		version=version+1
		WHERE id=$1 AND version=$17`,
		a.ID, a.CategoryID, a.Title, a.Summary, a.ContentDoc, a.CoverURL, a.TitleColor,
		a.AuthorID, a.AuthorName, a.Status, a.PublishedAt, a.IsPinned, a.PinnedAt,
		a.UpdatedAt, a.UpdatedBy, a.DeletedAt, a.Version)
	if err != nil {
		if isForeignKey(err) {
			return domain.ErrCategoryNotFound
		}
		return fmt.Errorf("content: update article: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrArticleVersionConflict
	}
	return nil
}

// ContentDocs 批量取正文（公开列表的简介兜底——只为 summary 为空的行补取）。
func (r *ArticleRepo) ContentDocs(ctx context.Context, ids []string) (map[string]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT id, content_doc FROM content_articles WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("content: content docs: %w", err)
	}
	defer rows.Close()
	out := make(map[string]string, len(ids))
	for rows.Next() {
		var id, doc string
		if err := rows.Scan(&id, &doc); err != nil {
			return nil, fmt.Errorf("content: scan content doc: %w", err)
		}
		out[id] = doc
	}
	return out, rows.Err()
}

// Purge 实现 application.ArticleRepo（仅删除回收站行）。
func (r *ArticleRepo) Purge(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM content_articles WHERE id=$1 AND deleted_at IS NOT NULL`, id)
	if err != nil {
		return fmt.Errorf("content: purge article: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrArticleNotFound
	}
	return nil
}

// ListAdmin 实现 application.ArticleRepo（默认 COALESCE(published_at, created_at) DESC, id DESC）。
// scheduled 视图以 DB 时钟 now() 判定（多节点一致；入参 now 保留给 fake/兼容）。
func (r *ArticleRepo) ListAdmin(ctx context.Context, q application.ArticleListQuery, _ time.Time) ([]*domain.Article, int64, error) {
	where := make([]string, 0, 6)
	args := make([]any, 0, 8)
	add := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	switch q.View {
	case "trash":
		where = append(where, "deleted_at IS NOT NULL")
	case "draft":
		where = append(where, "deleted_at IS NULL", "status = 0")
	case "published":
		// 已发布视图只含到点可见的文章；未来时间的定时文章归 scheduled 视图。
		where = append(where, "deleted_at IS NULL", "status = 1", "published_at <= now()")
	case "hidden":
		where = append(where, "deleted_at IS NULL", "status = 2")
	case "scheduled":
		where = append(where, "deleted_at IS NULL", "status = 1", "published_at > now()")
	default:
		where = append(where, "deleted_at IS NULL")
	}
	if len(q.CategoryIDs) > 0 {
		where = append(where, "category_id = ANY("+add(q.CategoryIDs)+")")
	}
	if q.Keyword != "" {
		p := add("%" + q.Keyword + "%")
		where = append(where, fmt.Sprintf("(title ILIKE %s ESCAPE '\\' OR summary ILIKE %s ESCAPE '\\')", p, p))
	}
	if q.Pinned != nil {
		where = append(where, "is_pinned = "+add(*q.Pinned))
	}
	whereSQL := " WHERE " + strings.Join(where, " AND ")
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM content_articles`+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("content: count articles: %w", err)
	}
	order := "COALESCE(published_at, created_at) DESC, id DESC"
	if q.SortField != "" {
		dir := "DESC"
		if !q.SortDesc {
			dir = "ASC"
		}
		switch q.SortField {
		case "created_at", "updated_at":
			order = q.SortField + " " + dir + ", id DESC"
		case "published_at":
			order = "published_at " + dir + " NULLS LAST, id DESC"
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	query := `SELECT ` + articleListCols + ` FROM content_articles` + whereSQL +
		" ORDER BY " + order + fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("content: list articles: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.Article, 0)
	for rows.Next() {
		a, err := scanArticle(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("content: scan article: %w", err)
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// ListClient 实现 application.ArticleRepo（仅可见文章；置顶优先；DB 时钟为准）。
// categoryIDs = 公开可见分类集（服务层已剔除停用分类及其子树）；
// includeUncategorized=true 时未分类文章同样可见。
func (r *ArticleRepo) ListClient(ctx context.Context, categoryIDs []string, includeUncategorized bool, offset, limit int, _ time.Time) ([]*domain.Article, int64, error) {
	where := []string{"deleted_at IS NULL", "status = 1", "published_at IS NOT NULL", "published_at <= now()"}
	if categoryIDs == nil {
		categoryIDs = []string{} // nil 会被编码成 NULL，= ANY(NULL) 永不命中
	}
	args := make([]any, 0, 4)
	args = append(args, categoryIDs)
	if includeUncategorized {
		where = append(where, fmt.Sprintf("(category_id IS NULL OR category_id = ANY($%d))", len(args)))
	} else {
		where = append(where, fmt.Sprintf("category_id = ANY($%d)", len(args)))
	}
	whereSQL := " WHERE " + strings.Join(where, " AND ")
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM content_articles`+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("content: count client articles: %w", err)
	}
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	query := `SELECT ` + articleListCols + ` FROM content_articles` + whereSQL +
		" ORDER BY is_pinned DESC, pinned_at DESC NULLS LAST, published_at DESC, id DESC" +
		fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("content: list client articles: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.Article, 0)
	for rows.Next() {
		a, err := scanArticle(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("content: scan client article: %w", err)
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}
