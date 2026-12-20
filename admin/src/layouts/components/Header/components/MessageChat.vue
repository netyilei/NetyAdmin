<template>
  <el-dialog v-model="visible" :title="dialogTitle" width="660px" append-to-body destroy-on-close>
    <div class="chat-box">
      <div class="chat-messages" ref="listRef">
        <div v-if="store.messagesError" class="chat-state">
          加载失败
          <el-button link type="primary" @click="store.loadActiveMessages(store.messages.length > 0)">重试</el-button>
        </div>
        <div v-else-if="store.messagesLoading && !store.messages.length" class="chat-state">加载中…</div>
        <el-empty v-else-if="!store.messages.length" :image-size="64" description="暂无消息，说点什么吧" />
        <template v-else>
          <div v-if="store.hasMoreMessages" class="chat-older">
            <el-button size="small" link :loading="store.messagesLoading" @click="store.loadActiveMessages(true)">
              加载更早消息
            </el-button>
          </div>
          <div v-for="m in store.messages" :key="m.id" class="chat-row" :class="{ mine: isMine(m) }">
            <div class="chat-bubble">
              <div class="chat-body">{{ m.body }}</div>
              <div class="chat-time">{{ fmtTime(m.created_at) }}</div>
            </div>
          </div>
        </template>
      </div>
      <div class="chat-input">
        <el-input
          v-model="draft"
          type="textarea"
          :rows="2"
          resize="none"
          maxlength="4000"
          show-word-limit
          placeholder="输入消息，Enter 发送，Shift+Enter 换行"
          @keydown.enter.exact="onEnter"
        />
        <el-button v-auth="'admin.message.chat.write'" type="primary" :loading="sending" :disabled="!canSend" @click="onSend">
          发送
        </el-button>
      </div>
    </div>
  </el-dialog>
</template>

<script setup lang="ts">
import { ElMessage } from "element-plus";
import { computed, nextTick, ref, watch } from "vue";

import type { ChatMessageRow } from "@/api/modules/message-center";
import { useAuthStore } from "@/stores/modules/auth";
import { useMessageCenterStore } from "@/stores/modules/messageCenter";
import { useUserStore } from "@/stores/modules/user";
import { fmtTime } from "@/utils/format";

const props = defineProps<{ modelValue: boolean }>();
const emit = defineEmits<{ (e: "update:modelValue", v: boolean): void }>();

const store = useMessageCenterStore();
const userStore = useUserStore();
const authStore = useAuthStore();
const canWrite = () => authStore.authButtonListGet.includes("admin.message.chat.write");
const draft = ref("");
const sending = ref(false);
const listRef = ref<HTMLElement | null>(null);

const visible = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit("update:modelValue", v)
});
const active = computed(() => store.activeConversation);
const dialogTitle = computed(() => {
  const peer = active.value?.peer;
  if (!peer) return "聊天";
  return `${peer.name || peer.username || peer.id} · ${peer.type === "admin" ? "管理员" : "用户"}`;
});
// 发送按钮的 v-auth 仅隐藏按钮；Enter 快捷键同样须权限校验（防绕过）
const canSend = computed(() => draft.value.trim().length > 0 && !sending.value && !!store.activeConversationId && canWrite());

const isMine = (m: ChatMessageRow) => m.sender_type === "admin" && m.sender_id === userStore.userInfo.id;

const scrollToBottom = async () => {
  await nextTick();
  const el = listRef.value;
  if (el) el.scrollTop = el.scrollHeight;
};

watch(
  () => store.messages.length,
  () => {
    void scrollToBottom();
  }
);
watch(
  () => store.activeConversationId,
  () => {
    draft.value = "";
    void scrollToBottom();
  }
);
watch(
  () => props.modelValue,
  open => {
    if (open) void scrollToBottom();
  }
);

const onSend = async () => {
  const body = draft.value.trim();
  if (!body || sending.value) return;
  sending.value = true;
  try {
    await store.sendMessage(body);
    draft.value = "";
    await scrollToBottom();
  } catch {
    ElMessage.error("消息发送失败，请重试");
  } finally {
    sending.value = false;
  }
};

const onEnter = (e: Event | KeyboardEvent) => {
  const ke = e as KeyboardEvent;
  if (ke.isComposing || ke.shiftKey) return;
  ke.preventDefault();
  void onSend();
};
</script>

<style scoped lang="scss">
.chat-box {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.chat-messages {
  height: 360px;
  overflow-y: auto;
  padding: 10px;
  background: var(--el-fill-color-lighter);
  border-radius: 6px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.chat-state {
  text-align: center;
  color: var(--el-text-color-secondary);
  font-size: 12px;
  padding: 24px 0;
}
.chat-older {
  text-align: center;
}
.chat-row {
  display: flex;
  &.mine {
    justify-content: flex-end;
    .chat-bubble {
      background: var(--el-color-primary);
      color: #fff;
      .chat-time {
        color: rgba(255, 255, 255, 0.75);
      }
    }
  }
}
.chat-bubble {
  max-width: 78%;
  padding: 8px 10px;
  border-radius: 8px;
  background: #fff;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.06);
}
.chat-body {
  font-size: 13px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}
.chat-time {
  margin-top: 3px;
  font-size: 11px;
  color: var(--el-text-color-secondary);
}
.chat-input {
  display: flex;
  align-items: flex-end;
  gap: 8px;
}
</style>
