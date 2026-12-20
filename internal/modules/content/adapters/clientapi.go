// clientapi.go：内容公开只读 API（无鉴权；由 cmd 注入公开读限流中间件）。
package adapters

import (
	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	contentapp "github.com/netyilei/netyadmin/internal/modules/content/application"
)

// RegisterClientRoutes 注册公开只读端点（clientapi 启用时由 cmd 调用；
// 不依赖 users 鉴权面——users 关闭时内容仍可读）。
func RegisterClientRoutes(registrar gin.IRouter, svc *contentapp.Service, rl gin.HandlerFunc) {
	root := registrar.Group("", middlewareIf(rl)...)
	root.GET("/articles", listClientArticlesHandler(svc))
	root.GET("/articles/:id", getClientArticleHandler(svc))
	root.GET("/article-categories", listClientCategoriesHandler(svc))
}

func middlewareIf(rl gin.HandlerFunc) []gin.HandlerFunc {
	if rl == nil {
		return nil
	}
	return []gin.HandlerFunc{rl}
}

// maxClientListPage 是公开列表页码上限（防超大 OFFSET 扫表与缓存键扩散；审计 #41）。
const maxClientListPage = 100

// @Summary 公开文章列表（仅已发布且到发布时间；置顶优先）
// @Tags content-client
// @ID client.content.articles.list
// @Param category_id query string false "分类 ID（含子分类）"
// @Param page query int false "页码（1-100）"
// @Param page_size query int false "页大小"
// @Success 200 {object} errorx.Envelope{data=transport.Page}
// @Failure 400 {object} errorx.Envelope
// @Router /client/v1/articles [get]
func listClientArticlesHandler(svc *contentapp.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, size := transport.BindPage(c)
		if page > maxClientListPage {
			transport.Fail(c, errorx.New(errorx.CodeValidationFailed, "reason", "page exceeds limit"))
			return
		}
		list, total, err := svc.ListArticlesClient(c.Request.Context(), c.Query("category_id"),
			transport.Offset(page, size), size)
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, transport.NewPage(articleDTOs(list, true, false), total, page, size))
	}
}

// @Summary 公开文章详情（返回安全渲染的 content_html；不可见一律 404）
// @Tags content-client
// @ID client.content.articles.get
// @Param id path string true "文章 ID"
// @Success 200 {object} errorx.Envelope{data=articleDTO}
// @Failure 404 {object} errorx.Envelope
// @Router /client/v1/articles/{id} [get]
func getClientArticleHandler(svc *contentapp.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, err := svc.GetArticleClient(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, articleClientDTO(a, true))
	}
}

// @Summary 公开分类树（仅启用且祖先均启用的分类）
// @Tags content-client
// @ID client.content.categories.list
// @Success 200 {object} errorx.Envelope
// @Router /client/v1/article-categories [get]
func listClientCategoriesHandler(svc *contentapp.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		tree, err := svc.ListCategoriesClient(c.Request.Context())
		if err != nil {
			transport.FailOf(c, mapContentError(err))
			return
		}
		transport.OK(c, gin.H{"list": publicCategoryTreeDTO(tree)})
	}
}
