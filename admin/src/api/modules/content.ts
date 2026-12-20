// 内容/文章模块 API（admin.content.*；字段名与后端 DTO snake_case 对齐）。
import http from "@/api";

export interface CategoryRow {
  id: string;
  parent_id: string;
  name: string;
  sort_order: number;
  status: number; // 1=启用 2=停用
  version: number;
  article_count?: number;
  created_at: string;
  updated_at: string;
  created_by?: string;
  updated_by?: string;
  children?: CategoryRow[];
}

export interface CategoryPayload {
  name: string;
  parent_id?: string;
  sort_order?: number;
  status?: number;
  version?: number;
}

export interface ArticleRow {
  id: string;
  category_id: string;
  title: string;
  summary: string;
  content?: Record<string, unknown>;
  content_html?: string;
  cover_url: string;
  title_color: string;
  author_id?: string;
  author_name: string;
  status: number; // 0=草稿 1=已发布 2=已隐藏
  published_at: string | null;
  is_pinned: boolean;
  pinned_at: string | null;
  version: number;
  created_at: string;
  updated_at: string;
  created_by?: string;
  updated_by?: string;
  deleted_at?: string | null;
}

export interface ArticlePayload {
  title: string;
  summary: string;
  content: Record<string, unknown>;
  category_id: string;
  cover_url: string;
  title_color: string;
  published_at: string | null;
  version?: number;
}

export interface ArticleFilters {
  view?: string;
  category_id?: string;
  keyword?: string;
  pinned?: string;
  sort?: string;
}

export const contentApi = {
  listCategories: () => http.get<{ list: CategoryRow[] }>("/admin/v1/article-categories"),
  createCategory: (data: CategoryPayload) => http.post<CategoryRow>("/admin/v1/article-categories", data),
  updateCategory: (id: string, data: CategoryPayload) => http.put<CategoryRow>(`/admin/v1/article-categories/${id}`, data),
  deleteCategory: (id: string) => http.delete(`/admin/v1/article-categories/${id}`),

  listArticles: (page: number, pageSize: number, filters: ArticleFilters = {}) =>
    http.page<ArticleRow>("/admin/v1/articles", page, pageSize, {
      view: filters.view,
      category_id: filters.category_id,
      keyword: filters.keyword,
      pinned: filters.pinned,
      sort: filters.sort
    }),
  getArticle: (id: string) => http.get<ArticleRow>(`/admin/v1/articles/${id}`),
  createArticle: (data: ArticlePayload) => http.post<ArticleRow>("/admin/v1/articles", data),
  updateArticle: (id: string, data: ArticlePayload) => http.put<ArticleRow>(`/admin/v1/articles/${id}`, data),
  publishArticle: (id: string) => http.post<ArticleRow>(`/admin/v1/articles/${id}/publish`),
  unpublishArticle: (id: string) => http.post<ArticleRow>(`/admin/v1/articles/${id}/unpublish`),
  pinArticle: (id: string) => http.post<ArticleRow>(`/admin/v1/articles/${id}/pin`),
  unpinArticle: (id: string) => http.post<ArticleRow>(`/admin/v1/articles/${id}/unpin`),
  deleteArticle: (id: string) => http.delete(`/admin/v1/articles/${id}`),
  restoreArticle: (id: string) => http.post<ArticleRow>(`/admin/v1/articles/${id}/restore`),
  purgeArticle: (id: string) => http.delete(`/admin/v1/articles/${id}/purge`),
  uploadImage: (file: File) => {
    const form = new FormData();
    form.append("file", file);
    return http.post<{ url: string }>("/admin/v1/article-images", form);
  }
};
