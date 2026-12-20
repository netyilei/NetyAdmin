// adminapi.go：内容管理端 API（分类/文章/图片上传；RBAC + 审计沿用 admin 组链）。
package adapters

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	// blank import 供 swag 解析 @Failure 注解引用（errorx.Envelope）
	_ "github.com/netyilei/netyadmin/internal/kernel/errorx"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	"github.com/netyilei/netyadmin/internal/modules/content/api/keys"
	contentapp "github.com/netyilei/netyadmin/internal/modules/content/application"
)

// AdminDeps 是管理端点依赖（cmd 组合根注入）。
type AdminDeps struct {
	Service    *contentapp.Service
	Authorizer authz.Authorizer
	OnDeny     func(*gin.Context, authn.Principal, string, string)
}

// RegisterAdminRoutes 注册内容管理端点（module.go 调用）。
func RegisterAdminRoutes(authed gin.IRouter, deps AdminDeps) {
	authzMW := transport.AuthzMiddleware(deps.Authorizer, transport.PrincipalFrom, deps.OnDeny)
	secured := func(perm string, h gin.HandlerFunc) []gin.HandlerFunc {
		return transport.Secured(authzMW, perm, h)
	}
	cats := authed.Group("/article-categories")
	cats.GET("", secured(keys.PermCategoriesList, listCategoriesHandler(deps))...)
	cats.POST("", secured(keys.PermCategoriesWrite, createCategoryHandler(deps))...)
	cats.PUT("/:id", secured(keys.PermCategoriesWrite, updateCategoryHandler(deps))...)
	cats.DELETE("/:id", secured(keys.PermCategoriesWrite, deleteCategoryHandler(deps))...)

	articles := authed.Group("/articles")
	articles.GET("", secured(keys.PermArticlesList, listArticlesHandler(deps))...)
	articles.POST("", secured(keys.PermArticlesWrite, createArticleHandler(deps))...)
	articles.GET("/:id", secured(keys.PermArticlesList, getArticleHandler(deps))...)
	articles.PUT("/:id", secured(keys.PermArticlesWrite, updateArticleHandler(deps))...)
	articles.POST("/:id/publish", secured(keys.PermArticlesPublish, publishArticleHandler(deps))...)
	articles.POST("/:id/unpublish", secured(keys.PermArticlesPublish, unpublishArticleHandler(deps))...)
	articles.POST("/:id/pin", secured(keys.PermArticlesWrite, pinArticleHandler(deps))...)
	articles.POST("/:id/unpin", secured(keys.PermArticlesWrite, unpinArticleHandler(deps))...)
	articles.DELETE("/:id", secured(keys.PermArticlesDelete, deleteArticleHandler(deps))...)
	articles.POST("/:id/restore", secured(keys.PermArticlesDelete, restoreArticleHandler(deps))...)
	articles.DELETE("/:id/purge", secured(keys.PermArticlesDelete, purgeArticleHandler(deps))...)

	authed.POST("/article-images", secured(keys.PermArticlesWrite, uploadImageHandler(deps))...)
}

type categoryRequest struct {
	Name      string `json:"name" validate:"required"`
	ParentID  string `json:"parent_id"`
	SortOrder int    `json:"sort_order"`
	Status    int16  `json:"status"`
	Version   int    `json:"version"`
}

type articleRequest struct {
	Title       string          `json:"title" validate:"required"`
	Summary     string          `json:"summary"`
	Content     json.RawMessage `json:"content" swaggertype:"object"`
	CategoryID  string          `json:"category_id"`
	CoverURL    string          `json:"cover_url"`
	TitleColor  string          `json:"title_color"`
	PublishedAt *time.Time      `json:"published_at"`
	Version     int             `json:"version"`
}

func contentOf(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return string(raw)
}

func actorID(c *gin.Context) string { return transport.PrincipalFrom(c).ID }

// @Summary 分类树（管理端，含停用与文章数）
// @Tags content
// @ID admin.content.categories.list
// @Success 200 {object} errorx.Envelope{data=object{list=[]categoryDTO}}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Router /admin/v1/article-categories [get]
func listCategoriesHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		tree, err := deps.Service.ListCategories(c.Request.Context(), true, true)
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, gin.H{"list": categoryTreeDTO(tree)})
	}
}

// @Summary 创建分类
// @Tags content
// @ID admin.content.categories.create
// @Accept json
// @Param body body categoryRequest true "分类"
// @Success 200 {object} errorx.Envelope{data=categoryDTO}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/article-categories [post]
func createCategoryHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req categoryRequest
		if !transport.Bind(c, &req) {
			return
		}
		cat, err := deps.Service.CreateCategory(c.Request.Context(), actorID(c), contentapp.CategoryInput{
			Name: req.Name, ParentID: req.ParentID, SortOrder: req.SortOrder, Status: req.Status,
		})
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, categoryDTOOf(cat, 0, nil))
	}
}

// @Summary 更新分类（父级变更防环 + 乐观锁）
// @Tags content
// @ID admin.content.categories.update
// @Accept json
// @Param id path string true "分类 ID"
// @Param body body categoryRequest true "分类（version 必填）"
// @Success 200 {object} errorx.Envelope{data=categoryDTO}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/article-categories/{id} [put]
func updateCategoryHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req categoryRequest
		if !transport.Bind(c, &req) {
			return
		}
		cat, err := deps.Service.UpdateCategory(c.Request.Context(), actorID(c), c.Param("id"), contentapp.CategoryInput{
			Name: req.Name, ParentID: req.ParentID, SortOrder: req.SortOrder, Status: req.Status, Version: req.Version,
		})
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, categoryDTOOf(cat, 0, nil))
	}
}

// @Summary 删除空叶子分类（有子分类或文章时 409）
// @Tags content
// @ID admin.content.categories.delete
// @Param id path string true "分类 ID"
// @Success 200 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/article-categories/{id} [delete]
func deleteCategoryHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := deps.Service.DeleteCategory(c.Request.Context(), c.Param("id")); err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, gin.H{})
	}
}

// @Summary 文章列表（默认文章时间倒序）
// @Tags content
// @ID admin.content.articles.list
// @Param view query string false "all|draft|published|hidden|scheduled|trash"
// @Param category_id query string false "分类（含子分类）"
// @Param keyword query string false "标题/简介关键词"
// @Param pinned query bool false "置顶过滤"
// @Param sort query string false "created_at|published_at|updated_at:asc|desc"
// @Param page query int false "页码"
// @Param page_size query int false "页大小"
// @Success 200 {object} errorx.Envelope{data=transport.Page}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Router /admin/v1/articles [get]
func listArticlesHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, size := transport.BindPage(c)
		var pinned *bool
		if raw := c.Query("pinned"); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				transport.FailOf(c, errorx.New(errorx.CodeInvalidParams))
				return
			}
			pinned = &v
		}
		list, total, err := deps.Service.ListArticlesAdmin(c.Request.Context(),
			c.Query("view"), c.Query("category_id"), c.Query("keyword"), pinned, c.Query("sort"),
			transport.Offset(page, size), size)
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, transport.NewPage(articleDTOs(list, false, false), total, page, size))
	}
}

// @Summary 文章详情（含 TipTap 文档 JSON）
// @Tags content
// @ID admin.content.articles.get
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Router /admin/v1/articles/{id} [get]
func getArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := deps.Service.GetArticleAdmin(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, true))
	}
}

// @Summary 创建文章草稿
// @Tags content
// @ID admin.content.articles.create
// @Accept json
// @Param body body articleRequest true "文章"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/articles [post]
func createArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req articleRequest
		if !transport.Bind(c, &req) {
			return
		}
		a, err := deps.Service.CreateArticle(c.Request.Context(), actorID(c), articleInputOf(req))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, true))
	}
}

func articleInputOf(req articleRequest) contentapp.ArticleInput {
	return contentapp.ArticleInput{
		Title: req.Title, Summary: req.Summary, ContentDoc: contentOf(req.Content),
		CategoryID: req.CategoryID, CoverURL: req.CoverURL, TitleColor: req.TitleColor,
		PublishedAt: req.PublishedAt, Version: req.Version,
	}
}

// @Summary 更新文章（全量替换 + 乐观锁）
// @Tags content
// @ID admin.content.articles.update
// @Accept json
// @Param id path string true "文章 ID"
// @Param body body articleRequest true "文章（version 必填）"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id} [put]
func updateArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req articleRequest
		if !transport.Bind(c, &req) {
			return
		}
		a, err := deps.Service.UpdateArticle(c.Request.Context(), actorID(c), c.Param("id"), articleInputOf(req))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, true))
	}
}

// @Summary 发布/显示文章（定时发布由 published_at 派生）
// @Tags content
// @ID admin.content.articles.publish
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id}/publish [post]
func publishArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := deps.Service.PublishArticle(c.Request.Context(), actorID(c), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, false))
	}
}

// @Summary 下线/隐藏文章
// @Tags content
// @ID admin.content.articles.unpublish
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id}/unpublish [post]
func unpublishArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := deps.Service.UnpublishArticle(c.Request.Context(), actorID(c), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, false))
	}
}

// @Summary 置顶文章
// @Tags content
// @ID admin.content.articles.pin
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id}/pin [post]
func pinArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := deps.Service.PinArticle(c.Request.Context(), actorID(c), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, false))
	}
}

// @Summary 取消置顶
// @Tags content
// @ID admin.content.articles.unpin
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id}/unpin [post]
func unpinArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := deps.Service.UnpinArticle(c.Request.Context(), actorID(c), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, false))
	}
}

// @Summary 移入回收站（软删）
// @Tags content
// @ID admin.content.articles.delete
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id} [delete]
func deleteArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := deps.Service.DeleteArticle(c.Request.Context(), actorID(c), c.Param("id")); err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, gin.H{})
	}
}

// @Summary 从回收站恢复
// @Tags content
// @ID admin.content.articles.restore
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id}/restore [post]
func restoreArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := deps.Service.RestoreArticle(c.Request.Context(), actorID(c), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleAdminDTO(a, false))
	}
}

// @Summary 彻底删除回收站文章
// @Tags content
// @ID admin.content.articles.purge
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Router /admin/v1/articles/{id}/purge [delete]
func purgeArticleHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := deps.Service.PurgeArticle(c.Request.Context(), c.Param("id")); err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, gin.H{})
	}
}

const uploadRequestOverhead = 1 << 20 // multipart 头部/表单字段冗余上限

// @Summary 上传文章图片（封面/正文共用；≤5MB；jpeg/png/webp/gif；禁 SVG）
// @Tags content
// @ID admin.content.article_images.upload
// @Accept mpfd
// @Param file formData file true "图片文件"
// @Success 200 {object} errorx.Envelope{data=object{url=string}}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/article-images [post]
func uploadImageHandler(deps AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, contentapp.MaxImageBytes+uploadRequestOverhead)
		file, err := c.FormFile("file")
		if err != nil {
			transport.FailOf(c, errorx.New(errorx.CodeInvalidParams, "reason", "file_required"))
			return
		}
		f, err := file.Open()
		if err != nil {
			transport.FailOf(c, errorx.New(errorx.CodeInvalidParams, "reason", "file_open_failed"))
			return
		}
		defer f.Close()
		url, err := deps.Service.UploadImage(c.Request.Context(), actorID(c), c.ClientIP(),
			file.Filename, file.Header.Get("Content-Type"), f)
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, gin.H{"url": url})
	}
}
