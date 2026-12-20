<template>
  <el-dialog v-model="visible" title="发起会话" width="420px" append-to-body>
    <el-form label-width="82px">
      <el-form-item label="对象类型">
        <el-select v-model="peerType" style="width: 100%" @change="onTypeChange">
          <el-option label="管理员" value="admin" />
          <el-option label="用户" value="user" />
        </el-select>
      </el-form-item>
      <el-form-item label="选择对象">
        <el-select v-model="peerId" filterable :loading="loading" placeholder="请选择" style="width: 100%">
          <el-option v-for="p in peers" :key="p.id" :label="p.label" :value="p.id" />
        </el-select>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" :loading="submitting" :disabled="!peerId" @click="onSubmit">开始聊天</el-button>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { ElMessage } from "element-plus";
import { computed, ref, watch } from "vue";

import http from "@/api";
import { adminApi } from "@/api/modules/identity";
import { messageCenterApi } from "@/api/modules/message-center";

interface PeerOption {
  id: string;
  label: string;
}

interface ChatUserRow {
  id: string;
  username: string;
  status: number;
}

const props = defineProps<{ modelValue: boolean }>();
const emit = defineEmits<{
  (e: "update:modelValue", v: boolean): void;
  (e: "created", conversationId: string): void;
}>();

const visible = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit("update:modelValue", v)
});

const peerType = ref<"admin" | "user">("admin");
const peerId = ref("");
const peers = ref<PeerOption[]>([]);
const loading = ref(false);
const submitting = ref(false);

const loadPeers = async () => {
  loading.value = true;
  peerId.value = "";
  try {
    if (peerType.value === "admin") {
      const resp = await adminApi.list(1, 100);
      peers.value = (resp?.data?.list ?? [])
        .filter(r => r.status === 1)
        .map(r => ({ id: r.id, label: r.name || r.username || r.id }));
    } else {
      const resp = await http.page<ChatUserRow>("/admin/v1/users", 1, 100);
      peers.value = (resp?.data?.list ?? []).filter(r => r.status === 1).map(r => ({ id: r.id, label: r.username || r.id }));
    }
  } catch {
    peers.value = [];
  } finally {
    loading.value = false;
  }
};

const onTypeChange = () => {
  void loadPeers();
};

watch(
  () => props.modelValue,
  open => {
    if (open) void loadPeers();
  }
);

const onSubmit = async () => {
  if (!peerId.value || submitting.value) return;
  submitting.value = true;
  try {
    const { data } = await messageCenterApi.ensureConversation(peerType.value, peerId.value);
    ElMessage.success("会话已就绪");
    visible.value = false;
    emit("created", data.conversation_id);
  } finally {
    submitting.value = false;
  }
};
</script>
