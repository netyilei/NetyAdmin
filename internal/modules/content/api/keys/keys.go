// Package keys 是 content 的权限码与缓存键唯一封装（权限码与 rbac_apis 种子 12575 同源）。
package keys

import (
	"strconv"
	"strings"
)

// 管理面权限码（路由声明 + rbac_apis 种子三元组对偶；check-rbac-perms 强制）。
const (
	PermArticlesList    = "admin.content.articles.list"
	PermArticlesWrite   = "admin.content.articles.write"
	PermArticlesPublish = "admin.content.articles.publish"
	PermArticlesDelete  = "admin.content.articles.delete"
	PermCategoriesList  = "admin.content.categories.list"
	PermCategoriesWrite = "admin.content.categories.write"
)

// Cache entity 名（与 module.yaml state.cache.entities 对应；Cache 平面 shared L2）。
const (
	CacheEntityCategoryTree  = "content.category_tree"
	CacheEntityArticleList   = "content.article_list"
	CacheEntityArticleDetail = "content.article_detail"
)

// CacheKeyCategoryTree 返回公开分类树缓存键参数。
func CacheKeyCategoryTree() string { return "public" }

// CacheKeyArticleDetail 返回公开文章详情缓存键参数。
func CacheKeyArticleDetail(id string) string { return id }

// CacheKeyArticleList 返回公开文章列表缓存键参数（category|offset|limit）。
func CacheKeyArticleList(categoryID string, offset, limit int) string {
	return categoryID + "|" + strconv.Itoa(offset) + "|" + strconv.Itoa(limit)
}

// ParseArticleListCacheKey 解析公开文章列表缓存键参数。
func ParseArticleListCacheKey(key string) (categoryID string, offset, limit int, ok bool) {
	parts := strings.Split(key, "|")
	if len(parts) != 3 {
		return "", 0, 0, false
	}
	off, err1 := strconv.Atoi(parts[1])
	lim, err2 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil {
		return "", 0, 0, false
	}
	return parts[0], off, lim, true
}
