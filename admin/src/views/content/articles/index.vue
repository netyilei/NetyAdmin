<script setup lang="ts" name="ContentArticles">
// 文章管理：筛选/默认文章时间倒序/显示开关/置顶/回收站/编辑抽屉。
import { ElMessage, ElMessageBox } from "element-plus";
import { onMounted, reactive, ref, watch } from "vue";
import { useRoute } from "vue-router";

import { contentApi, type ArticleRow, type CategoryRow } from "@/api/modules/content";
import { CONTENT_DEFAULT_TITLE_COLOR } from "@/views/content/constants";
import { fmtTime } from "@/utils/format";

import ArticleEditor from "./components/ArticleEditor.vue";

const viewOptions = [
  { label: "全部", value: "all" },
  { label: "已发布", value: "published" },
  { label: "草稿", value: "draft" },
  { label: "已隐藏", value: "hidden" },
  { label: "定时发布", value: "scheduled" },
  { label: "回收站", value: "trash" }
];
const sortOptions = [
  { label: "默认（文章时间倒序）", value: "" },
  { label: "创建时间倒序", value: "created_at:desc" },
  { label: "创建时间正序", value: "created_at:asc" },
  { label: "发布时间倒序", value: "published_at:desc" },
  { label: "更新时间倒序", value: "updated_at:desc" }
];

const loading = ref(false);
const categories = ref<CategoryRow[]>([]);
const rows = ref<ArticleRow[]>([]);
const total = ref(0);
const editorVisible = ref(false);
const editorId = ref("");

const query = reactive({
  page: 1,
  page_size: 10,
  view: "all",
  category_id: "",
  keyword: "",
  sort: ""
});

const loadCategories = async () => {
  const { data } = await contentApi.listCategories();
  categories.value = data.list;
};

const load = async () => {
  loading.value = true;
  try {
    const { data } = await contentApi.listArticles(query.page, query.page_size, {
      view: query.view,
      category_id: query.category_id,
      keyword: query.keyword,
      sort: query.sort
    });
    rows.value = data.list;
    total.value = data.total;
  } finally {
    loading.value = false;
  }
};

const search = () => {
  query.page = 1;
  load();
};

const isScheduled = (row: ArticleRow) =>
  row.status === 1 && !!row.published_at && new Date(row.published_at).getTime() > Date.now();

const statusText = (row: ArticleRow) => {
  if (row.deleted_at) return "回收站";
  if (row.status === 0) return "草稿";
  if (row.status === 2) return "已隐藏";
  return isScheduled(row) ? "定时发布" : "已发布";
};
const statusType = (row: ArticleRow) => {
  if (row.deleted_at) return "danger";
  if (row.status === 0) return "info";
  if (row.status === 2) return "warning";
  return isScheduled(row) ? "warning" : "success";
};

const onToggleVisible = async (row: ArticleRow, val: boolean) => {
  if (val) {
    await contentApi.publishArticle(row.id);
    ElMessage.success("已发布");
  } else {
    await ElMessageBox.confirm("下线后客户端不再展示该文章，确认隐藏？", "隐藏确认", { type: "warning" });
    await contentApi.unpublishArticle(row.id);
    ElMessage.success("已隐藏");
  }
  await load();
};

const onPublishDraft = async (row: ArticleRow) => {
  await contentApi.publishArticle(row.id);
  ElMessage.success("已发布");
  await load();
};

const onTogglePin = async (row: ArticleRow) => {
  if (row.is_pinned) await contentApi.unpinArticle(row.id);
  else await contentApi.pinArticle(row.id);
  ElMessage.success(row.is_pinned ? "已取消置顶" : "已置顶");
  await load();
};

const onDelete = async (row: ArticleRow) => {
  await ElMessageBox.confirm(`将「${row.title}」移入回收站？`, "删除确认", { type: "warning" });
  await contentApi.deleteArticle(row.id);
  ElMessage.success("已移入回收站");
  await load();
};

const onRestore = async (row: ArticleRow) => {
  await contentApi.restoreArticle(row.id);
  ElMessage.success("已恢复");
  await load();
};

const onPurge = async (row: ArticleRow) => {
  await ElMessageBox.confirm(`彻底删除「${row.title}」后不可恢复，确认？`, "彻底删除", { type: "warning" });
  await contentApi.purgeArticle(row.id);
  ElMessage.success("已彻底删除");
  await load();
};

const openCreate = () => {
  editorId.value = "";
  editorVisible.value = true;
};

const openEdit = (row: ArticleRow) => {
  editorId.value = row.id;
  editorVisible.value = true;
};

const route = useRoute();
const openArticleFromQuery = () => {
  const aid = typeof route.query.article_id === "string" ? route.query.article_id : "";
  if (!aid) return;
  editorId.value = aid;
  editorVisible.value = true;
};

onMounted(async () => {
  await Promise.all([loadCategories(), load()]);
  openArticleFromQuery();
});
watch(() => route.query.article_id, openArticleFromQuery);
</script>

<template>
  <div class="table-box">
    <div class="card content-box">
      <div class="page-header">
        <span class="page-title">文章管理</span>
        <el-button v-auth="'admin.content.articles.write'" type="primary" @click="openCreate">新建文章</el-button>
      </div>

      <div class="filter-bar">
        <el-input
          v-model="query.keyword"
          placeholder="标题/简介关键词"
          clearable
          style="width: 200px"
          @keyup.enter="search"
          @clear="search"
        />
        <el-tree-select
          v-model="query.category_id"
          :data="categories"
          :props="{ label: 'name', children: 'children' }"
          node-key="id"
          check-strictly
          clearable
          placeholder="全部分类"
          style="width: 180px"
          @change="search"
        />
        <el-select v-model="query.view" style="width: 130px" @change="search">
          <el-option v-for="v in viewOptions" :key="v.value" :label="v.label" :value="v.value" />
        </el-select>
        <el-select v-model="query.sort" style="width: 200px" @change="search">
          <el-option v-for="s in sortOptions" :key="s.value" :label="s.label" :value="s.value" />
        </el-select>
        <el-button type="primary" @click="search">查询</el-button>
      </div>

      <el-table v-loading="loading" :data="rows" border stripe>
        <el-table-column label="封面" width="86" align="center">
          <template #default="{ row }">
            <el-image v-if="row.cover_url" :src="row.cover_url" fit="cover" class="cover-thumb" />
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="标题" min-width="240">
          <template #default="{ row }">
            <div class="title-cell">
              <span class="article-title" :style="{ color: row.title_color || CONTENT_DEFAULT_TITLE_COLOR }">
                {{ row.title }}
              </span>
              <el-tag v-if="row.is_pinned" size="small" type="danger" effect="plain">置顶</el-tag>
            </div>
            <div v-if="row.summary" class="summary-line">{{ row.summary }}</div>
          </template>
        </el-table-column>
        <el-table-column prop="author_name" label="发布人" width="120" show-overflow-tooltip />
        <el-table-column label="发布日期" width="170">
          <template #default="{ row }">{{ fmtTime(row.published_at) }}</template>
        </el-table-column>
        <el-table-column label="状态" width="100" align="center">
          <template #default="{ row }">
            <el-tag :type="statusType(row)" size="small">{{ statusText(row) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="170">
          <template #default="{ row }">{{ fmtTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="300" fixed="right">
          <template #default="{ row }">
            <template v-if="row.deleted_at">
              <el-button v-auth="'admin.content.articles.delete'" size="small" type="success" link @click="onRestore(row)">
                恢复
              </el-button>
              <el-button v-auth="'admin.content.articles.delete'" size="small" type="danger" link @click="onPurge(row)">
                彻底删除
              </el-button>
            </template>
            <template v-else>
              <el-button v-auth="'admin.content.articles.write'" size="small" type="primary" link @click="openEdit(row)">
                编辑
              </el-button>
              <el-button
                v-if="row.status === 0"
                v-auth="'admin.content.articles.publish'"
                size="small"
                type="success"
                link
                @click="onPublishDraft(row)"
              >
                发布
              </el-button>
              <el-switch
                v-else
                v-auth="'admin.content.articles.publish'"
                :model-value="row.status === 1"
                inline-prompt
                active-text="显"
                inactive-text="隐"
                @change="(v: string | number | boolean) => onToggleVisible(row, !!v)"
              />
              <el-button v-auth="'admin.content.articles.write'" size="small" link @click="onTogglePin(row)">
                {{ row.is_pinned ? "取消置顶" : "置顶" }}
              </el-button>
              <el-button v-auth="'admin.content.articles.delete'" size="small" type="danger" link @click="onDelete(row)">
                删除
              </el-button>
            </template>
          </template>
        </el-table-column>
      </el-table>

      <div class="pagination-wrap">
        <el-pagination
          layout="total, sizes, prev, pager, next"
          :total="total"
          :page-size="query.page_size"
          :page-sizes="[10, 20, 50]"
          :current-page="query.page"
          @size-change="
            (s: number) => {
              query.page_size = s;
              query.page = 1;
              load();
            }
          "
          @current-change="
            (p: number) => {
              query.page = p;
              load();
            }
          "
        />
      </div>
    </div>

    <ArticleEditor v-model="editorVisible" :article-id="editorId" :categories="categories" @saved="load" />
  </div>
</template>

<style scoped lang="scss">
.page-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 14px;
}
.page-title {
  font-size: 16px;
  font-weight: 600;
}
.filter-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.cover-thumb {
  width: 62px;
  height: 40px;
  border-radius: 3px;
}
.muted {
  color: var(--el-text-color-placeholder);
}
.title-cell {
  display: flex;
  gap: 6px;
  align-items: center;
}
.article-title {
  font-weight: 600;
}
.summary-line {
  margin-top: 2px;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pagination-wrap {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
}
</style>
