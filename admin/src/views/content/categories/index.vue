<script setup lang="ts" name="ContentCategories">
// 分类管理：无限层级树、父级/排序/启停、空叶子删除保护。
import { ElMessage, ElMessageBox } from "element-plus";
import { computed, onMounted, reactive, ref } from "vue";

import { contentApi, type CategoryPayload, type CategoryRow } from "@/api/modules/content";

const loading = ref(false);
const saving = ref(false);
const rows = ref<CategoryRow[]>([]);
const dialogVisible = ref(false);
const editRow = ref<CategoryRow | null>(null);

const form = reactive({
  name: "",
  parent_id: "",
  sort_order: 0,
  status: 1,
  version: 0
});

const load = async () => {
  loading.value = true;
  try {
    const { data } = await contentApi.listCategories();
    rows.value = data.list;
  } finally {
    loading.value = false;
  }
};
onMounted(load);

const filterOutSubtree = (nodes: CategoryRow[], excludeId: string): CategoryRow[] => {
  const out: CategoryRow[] = [];
  for (const n of nodes) {
    if (n.id === excludeId) continue;
    out.push({ ...n, children: n.children ? filterOutSubtree(n.children, excludeId) : undefined });
  }
  return out;
};

const parentOptions = computed(() => (editRow.value ? filterOutSubtree(rows.value, editRow.value.id) : rows.value));

const openCreate = (parent?: CategoryRow) => {
  editRow.value = null;
  Object.assign(form, {
    name: "",
    parent_id: parent?.id || "",
    sort_order: 0,
    status: 1,
    version: 0
  });
  dialogVisible.value = true;
};

const openEdit = (row: CategoryRow) => {
  editRow.value = row;
  Object.assign(form, {
    name: row.name,
    parent_id: row.parent_id || "",
    sort_order: row.sort_order,
    status: row.status,
    version: row.version
  });
  dialogVisible.value = true;
};

const onSubmit = async () => {
  if (!form.name.trim()) {
    ElMessage.warning("请输入分类名称");
    return;
  }
  const payload: CategoryPayload = {
    name: form.name,
    parent_id: form.parent_id || "",
    sort_order: Number(form.sort_order) || 0,
    status: form.status,
    version: editRow.value ? form.version : undefined
  };
  saving.value = true;
  try {
    if (editRow.value) await contentApi.updateCategory(editRow.value.id, payload);
    else await contentApi.createCategory(payload);
    ElMessage.success(editRow.value ? "分类已更新" : "分类已创建");
    dialogVisible.value = false;
    await load();
  } finally {
    saving.value = false;
  }
};

const onDelete = async (row: CategoryRow) => {
  const desc = row.article_count ? `（直接归属文章 ${row.article_count} 篇）` : "";
  await ElMessageBox.confirm(`删除分类「${row.name}」${desc}？有子分类或文章时将被拒绝。`, "删除确认", {
    type: "warning"
  });
  await contentApi.deleteCategory(row.id);
  ElMessage.success("分类已删除");
  await load();
};
</script>

<template>
  <div class="table-box">
    <div class="card content-box">
      <div class="page-header">
        <span class="page-title">分类管理</span>
        <el-button v-auth="'admin.content.categories.write'" type="primary" @click="openCreate()">新建分类</el-button>
      </div>

      <el-table v-loading="loading" :data="rows" row-key="id" border default-expand-all :tree-props="{ children: 'children' }">
        <el-table-column prop="name" label="分类名称" min-width="220" />
        <el-table-column prop="sort_order" label="排序" width="90" align="center" />
        <el-table-column label="直接文章数" width="110" align="center">
          <template #default="{ row }">{{ row.article_count ?? 0 }}</template>
        </el-table-column>
        <el-table-column label="状态" width="90" align="center">
          <template #default="{ row }">
            <el-tag :type="row.status === 1 ? 'success' : 'info'" size="small">
              {{ row.status === 1 ? "启用" : "停用" }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="220" fixed="right">
          <template #default="{ row }">
            <el-button v-auth="'admin.content.categories.write'" size="small" type="primary" link @click="openEdit(row)">
              编辑
            </el-button>
            <el-button v-auth="'admin.content.categories.write'" size="small" type="primary" link @click="openCreate(row)">
              新建子分类
            </el-button>
            <el-button v-auth="'admin.content.categories.write'" size="small" type="danger" link @click="onDelete(row)">
              删除
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <el-dialog v-model="dialogVisible" :title="editRow ? '编辑分类' : '新建分类'" width="480px">
      <el-form label-width="90px">
        <el-form-item label="名称" required>
          <el-input v-model="form.name" maxlength="50" show-word-limit placeholder="分类名称" />
        </el-form-item>
        <el-form-item label="父分类">
          <el-tree-select
            v-model="form.parent_id"
            :data="parentOptions"
            :props="{ label: 'name', children: 'children' }"
            node-key="id"
            check-strictly
            clearable
            placeholder="不选=顶级分类"
            style="width: 100%"
          />
        </el-form-item>
        <el-form-item label="排序">
          <el-input-number v-model="form.sort_order" :min="-9999" :max="9999" />
          <span class="hint">同级值小在前</span>
        </el-form-item>
        <el-form-item label="状态">
          <el-radio-group v-model="form.status">
            <el-radio :value="1">启用</el-radio>
            <el-radio :value="2">停用</el-radio>
          </el-radio-group>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="onSubmit">保存</el-button>
      </template>
    </el-dialog>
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
.hint {
  margin-left: 8px;
  color: var(--el-text-color-secondary);
  font-size: 12px;
}
</style>
