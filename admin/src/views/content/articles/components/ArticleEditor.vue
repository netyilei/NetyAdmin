<script setup lang="ts" name="ContentArticleEditor">
import { ElMessage, ElMessageBox } from "element-plus";
import { computed, defineAsyncComponent, reactive, ref, watch } from "vue";

import { contentApi, type ArticlePayload, type ArticleRow, type CategoryRow } from "@/api/modules/content";
import {
  CONTENT_DEFAULT_TITLE_COLOR,
  CONTENT_IMAGE_ACCEPT,
  CONTENT_TITLE_COLORS,
  contentImageError
} from "@/views/content/constants";

const RichTextEditor = defineAsyncComponent(() => import("./RichTextEditor.vue"));

const props = defineProps<{ modelValue: boolean; articleId: string; categories: CategoryRow[] }>();
const emit = defineEmits<{
  (e: "update:modelValue", v: boolean): void;
  (e: "saved", row: ArticleRow): void;
}>();

const emptyDoc = { type: "doc", content: [{ type: "paragraph" }] };
const presetColors = CONTENT_TITLE_COLORS;
const currentId = ref("");
const loading = ref(false);
const saving = ref(false);
const coverUploading = ref(false);
const coverInput = ref<HTMLInputElement | null>(null);

const form = reactive({
  title: "",
  summary: "",
  content: emptyDoc as Record<string, unknown>,
  category_id: "",
  cover_url: "",
  title_color: CONTENT_DEFAULT_TITLE_COLOR,
  published_at: null as Date | null,
  is_pinned: false,
  version: 0,
  status: 0
});

const visible = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit("update:modelValue", v)
});

// 脏检查基线：表单序列化快照对比（保存/加载成功后刷新基线；审计 #14）。
let baseline = "";
const snapshot = () => JSON.stringify(form);
const commitBaseline = () => {
  baseline = snapshot();
};
const dirty = computed(() => snapshot() !== baseline);

const reset = () => {
  currentId.value = "";
  Object.assign(form, {
    title: "",
    summary: "",
    content: JSON.parse(JSON.stringify(emptyDoc)),
    category_id: "",
    cover_url: "",
    title_color: CONTENT_DEFAULT_TITLE_COLOR,
    published_at: null,
    is_pinned: false,
    version: 0,
    status: 0
  });
};

// withContent=false：动作响应（保存/发布/下线/置顶）不回灌正文——避免服务端
// 规范化结果回写覆盖编辑器内正在编辑的文档/光标（审计 #14）。
const hydrate = (row: ArticleRow, withContent = true) => {
  currentId.value = row.id;
  form.title = row.title;
  form.summary = row.summary;
  if (withContent && row.content !== undefined) form.content = row.content;
  form.category_id = row.category_id || "";
  form.cover_url = row.cover_url || "";
  form.title_color = row.title_color || CONTENT_DEFAULT_TITLE_COLOR;
  form.published_at = row.published_at ? new Date(row.published_at) : null;
  form.is_pinned = row.is_pinned;
  form.version = row.version;
  form.status = row.status;
};

const load = async () => {
  reset();
  commitBaseline();
  if (!props.articleId) return;
  loading.value = true;
  try {
    const { data } = await contentApi.getArticle(props.articleId);
    hydrate(data);
    commitBaseline();
  } catch {
    // 加载失败关闭抽屉（不留空表单被误保存；HTTP 拦截器已提示错误）
    visible.value = false;
  } finally {
    loading.value = false;
  }
};

const onBeforeClose = async (done: () => void) => {
  if (!dirty.value) return done();
  try {
    await ElMessageBox.confirm("有未保存的修改，确认放弃？", "离开确认", { type: "warning" });
    done();
  } catch {
    /* 用户取消——留在编辑器 */
  }
};

const requestClose = () => {
  if (!dirty.value) {
    visible.value = false;
    return;
  }
  void onBeforeClose(() => {
    visible.value = false;
  });
};

watch(
  () => [props.modelValue, props.articleId] as const,
  ([open]) => {
    if (open) load();
  }
);

const payload = (): ArticlePayload => ({
  title: form.title,
  summary: form.summary,
  content: form.content,
  category_id: form.category_id || "",
  cover_url: form.cover_url || "",
  title_color: form.title_color || CONTENT_DEFAULT_TITLE_COLOR,
  published_at: form.published_at ? form.published_at.toISOString() : null,
  version: form.version || undefined
});

const save = async (): Promise<ArticleRow | null> => {
  if (!form.title.trim()) {
    ElMessage.warning("请填写文章标题");
    return null;
  }
  saving.value = true;
  try {
    let row: ArticleRow;
    if (!currentId.value) {
      const { data } = await contentApi.createArticle(payload());
      row = data;
    } else {
      const { data } = await contentApi.updateArticle(currentId.value, payload());
      row = data;
    }
    if (form.is_pinned !== row.is_pinned) {
      const res = form.is_pinned ? await contentApi.pinArticle(row.id) : await contentApi.unpinArticle(row.id);
      row = res.data;
    }
    hydrate(row, false);
    commitBaseline();
    emit("saved", row);
    return row;
  } finally {
    saving.value = false;
  }
};

const onSave = async () => {
  if (await save()) ElMessage.success("已保存");
};

const onSaveAndPublish = async () => {
  const row = await save();
  if (!row) return;
  const { data } = await contentApi.publishArticle(row.id);
  hydrate(data, false);
  commitBaseline();
  emit("saved", data);
  ElMessage.success("已发布");
};

const onUnpublish = async () => {
  if (!currentId.value) return;
  await ElMessageBox.confirm("下线后客户端将不再展示该文章，确认下线？", "下线确认", { type: "warning" });
  const { data } = await contentApi.unpublishArticle(currentId.value);
  hydrate(data, false);
  commitBaseline();
  emit("saved", data);
  ElMessage.success("已下线");
};

const onPickCover = () => coverInput.value?.click();
const onCoverChange = async (e: Event) => {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  const imageErr = contentImageError(file);
  if (imageErr) {
    ElMessage.error(imageErr);
    return;
  }
  coverUploading.value = true;
  try {
    const { data } = await contentApi.uploadImage(file);
    form.cover_url = data.url;
  } finally {
    coverUploading.value = false;
  }
};

const onColorChange = (v: string | null) => {
  form.title_color = v || CONTENT_DEFAULT_TITLE_COLOR;
};
</script>

<template>
  <el-drawer
    v-model="visible"
    :size="'82%'"
    :destroy-on-close="false"
    :close-on-click-modal="false"
    :before-close="onBeforeClose"
  >
    <template #header>
      <div class="editor-header">
        <span>{{ currentId ? "编辑文章" : "新建文章" }}</span>
        <el-tag v-if="currentId" size="small" :type="form.status === 1 ? 'success' : form.status === 0 ? 'info' : 'warning'">
          {{ form.status === 1 ? "已发布" : form.status === 0 ? "草稿" : "已隐藏" }}
        </el-tag>
        <el-tag v-if="form.is_pinned" size="small" type="danger">置顶</el-tag>
      </div>
    </template>

    <div v-loading="loading" class="editor-grid">
      <div class="editor-main">
        <el-input v-model="form.title" placeholder="文章标题（必填）" maxlength="200" show-word-limit size="large" />
        <el-input
          v-model="form.summary"
          class="summary-input"
          type="textarea"
          :rows="2"
          maxlength="500"
          show-word-limit
          placeholder="文章简介（可空；为空时客户端用正文前 160 字兜底）"
        />
        <RichTextEditor v-model="form.content" />
      </div>

      <div class="editor-side">
        <el-card shadow="never">
          <template #header>发布设置</template>
          <el-form label-position="top" size="small">
            <el-form-item label="分类">
              <el-tree-select
                v-model="form.category_id"
                :data="categories"
                :props="{ label: 'name', children: 'children' }"
                node-key="id"
                check-strictly
                clearable
                placeholder="未分类"
                style="width: 100%"
              />
            </el-form-item>
            <el-form-item label="发布日期（未来时间 = 定时显示）">
              <el-date-picker
                v-model="form.published_at"
                type="datetime"
                placeholder="发布时为空则自动填当前时间"
                style="width: 100%"
              />
            </el-form-item>
            <el-form-item label="置顶">
              <el-switch v-model="form.is_pinned" />
              <span class="hint">仅影响客户端排序</span>
            </el-form-item>
            <el-form-item label="标题颜色">
              <div class="color-row">
                <el-color-picker
                  :model-value="form.title_color || CONTENT_DEFAULT_TITLE_COLOR"
                  :predefine="presetColors"
                  :show-alpha="false"
                  @change="onColorChange"
                />
                <span class="color-preview" :style="{ color: form.title_color || CONTENT_DEFAULT_TITLE_COLOR }">{{
                  form.title || "标题预览"
                }}</span>
                <el-button link type="primary" @click="form.title_color = CONTENT_DEFAULT_TITLE_COLOR"> 默认 </el-button>
              </div>
            </el-form-item>
            <el-form-item label="封面图">
              <div class="cover-box">
                <el-image v-if="form.cover_url" :src="form.cover_url" fit="cover" class="cover-preview" />
                <div v-else class="cover-empty">未设置封面</div>
                <div class="cover-actions">
                  <el-button size="small" :loading="coverUploading" @click="onPickCover">上传封面</el-button>
                  <el-button v-if="form.cover_url" size="small" link type="danger" @click="form.cover_url = ''">移除</el-button>
                </div>
                <input ref="coverInput" type="file" :accept="CONTENT_IMAGE_ACCEPT" hidden @change="onCoverChange" />
              </div>
            </el-form-item>
          </el-form>
        </el-card>
      </div>
    </div>

    <template #footer>
      <div class="editor-footer">
        <el-button @click="requestClose">取消</el-button>
        <el-button v-if="currentId && form.status === 1" type="warning" plain @click="onUnpublish">下线</el-button>
        <el-button :loading="saving" @click="onSave">保存</el-button>
        <el-button type="primary" :loading="saving" @click="onSaveAndPublish">保存并发布</el-button>
      </div>
    </template>
  </el-drawer>
</template>

<style scoped lang="scss">
.editor-header {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: 16px;
  font-weight: 600;
}
.editor-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 300px;
  gap: 16px;
}
.editor-main {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
}
.editor-side {
  .el-card {
    border: 1px solid var(--el-border-color-lighter);
  }
}
.summary-input {
  margin-top: 2px;
}
.color-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  width: 100%;
}
.color-preview {
  max-width: 110px;
  overflow: hidden;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cover-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}
.cover-preview,
.cover-empty {
  width: 100%;
  height: 130px;
  border-radius: 4px;
}
.cover-empty {
  display: flex;
  align-items: center;
  justify-content: center;
  border: 1px dashed var(--el-border-color);
  color: var(--el-text-color-placeholder);
  font-size: 12px;
}
.cover-actions {
  display: flex;
  gap: 8px;
}
.hint {
  margin-left: 8px;
  color: var(--el-text-color-secondary);
  font-size: 12px;
}
.editor-footer {
  display: flex;
  gap: 8px;
  justify-content: flex-end;
}
@media (max-width: 1100px) {
  .editor-grid {
    grid-template-columns: 1fr;
  }
}
</style>
