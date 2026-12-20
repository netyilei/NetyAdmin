<template>
  <div class="message">
    <el-popover placement="bottom" :width="390" trigger="click" @show="onPopoverShow">
      <template #reference>
        <el-badge :value="store.badgeTotal" :hidden="!store.badgeTotal" :max="99" class="message-badge">
          <i
            :class="'iconfont icon-xiaoxi'"
            class="toolBar-icon"
            role="button"
            tabindex="0"
            aria-label="消息中心"
            title="消息中心"
          ></i>
        </el-badge>
      </template>

      <div class="message-panel">
        <div v-if="!store.summaryLoaded && !store.summaryError" class="panel-state">加载中…</div>
        <div v-else-if="!store.summaryLoaded && store.summaryError" class="panel-state">
          加载失败
          <el-button link type="primary" @click="onPopoverShow">重试</el-button>
        </div>
        <el-tabs v-else v-model="activeTab">
          <el-tab-pane v-if="store.summary.available.todo" name="todo">
            <template #label>
              <span
                >待办 <em v-if="store.summary.todo_open" class="tab-count">{{ store.summary.todo_open }}</em></span
              >
            </template>
            <div class="panel-list">
              <div v-if="store.todoError" class="panel-state">
                加载失败
                <el-button link type="primary" @click="store.loadTodos(true)">重试</el-button>
              </div>
              <div v-else-if="store.todoLoading && !store.todos.length" class="panel-state">加载中…</div>
              <el-empty v-else-if="!store.todos.length" :image-size="64" description="暂无待办" />
              <div v-for="row in store.todos" :key="row.id" class="panel-item">
                <div class="item-main" @click="goTodo(row)">
                  <div class="item-title">{{ row.title }}</div>
                  <div v-if="row.description" class="item-summary">{{ row.description }}</div>
                  <div class="item-meta">
                    <el-tag size="small" :type="priorityType(row.priority)">{{ priorityText(row.priority) }}</el-tag>
                    <span v-if="row.due_at">截止 {{ fmtTime(row.due_at) }}</span>
                  </div>
                </div>
                <div class="item-actions">
                  <el-button
                    v-auth="'admin.message.todo.write'"
                    size="small"
                    type="success"
                    link
                    :loading="store.todoBusy === row.id"
                    :disabled="!!store.todoBusy"
                    @click="onCompleteTodo(row)"
                  >
                    完成
                  </el-button>
                  <el-button
                    v-auth="'admin.message.todo.write'"
                    size="small"
                    type="info"
                    link
                    :disabled="!!store.todoBusy"
                    @click="onCancelTodo(row)"
                  >
                    取消
                  </el-button>
                </div>
              </div>
              <el-button v-if="store.todos.length < store.todoTotal" size="small" link @click="store.loadTodos(false)">
                加载更多
              </el-button>
            </div>
          </el-tab-pane>

          <el-tab-pane v-if="store.summary.available.notice" name="notice">
            <template #label>
              <span
                >通知 <em v-if="store.summary.notice_unread" class="tab-count">{{ store.summary.notice_unread }}</em></span
              >
            </template>
            <div class="panel-list">
              <div class="panel-tools">
                <el-button
                  v-auth="'admin.message.notice.read'"
                  size="small"
                  link
                  :disabled="!store.summary.notice_unread"
                  @click="onReadAll"
                >
                  全部已读
                </el-button>
              </div>
              <div v-if="store.noticeError" class="panel-state">
                加载失败
                <el-button link type="primary" @click="store.loadNotices(true)">重试</el-button>
              </div>
              <div v-else-if="store.noticeLoading && !store.notices.length" class="panel-state">加载中…</div>
              <el-empty v-else-if="!store.notices.length" :image-size="64" description="暂无通知" />
              <div
                v-for="row in store.notices"
                :key="row.id"
                class="panel-item notice-item"
                :class="{ unread: !row.is_read }"
                @click="onClickNotice(row)"
              >
                <span v-if="!row.is_read" class="unread-dot" />
                <div class="item-main">
                  <div class="item-title">
                    <el-tag size="small" :type="levelType(row.level)" effect="plain">{{ levelText(row.level) }}</el-tag>
                    {{ row.title }}
                  </div>
                  <div v-if="row.summary" class="item-summary">{{ row.summary }}</div>
                  <div class="item-meta">{{ fmtTime(row.created_at) }}</div>
                </div>
              </div>
              <el-button v-if="store.notices.length < store.noticeTotal" size="small" link @click="store.loadNotices(false)">
                加载更多
              </el-button>
            </div>
          </el-tab-pane>

          <el-tab-pane v-if="store.summary.available.chat" name="chat">
            <template #label>
              <span
                >聊天 <em v-if="store.summary.chat_unread" class="tab-count">{{ store.summary.chat_unread }}</em></span
              >
            </template>
            <div class="panel-list">
              <div class="panel-tools">
                <el-button v-auth="'admin.message.chat.write'" size="small" type="primary" link @click="newChatVisible = true">
                  发起会话
                </el-button>
              </div>
              <div v-if="store.conversationError" class="panel-state">
                加载失败
                <el-button link type="primary" @click="store.loadConversations(true)">重试</el-button>
              </div>
              <div v-else-if="store.conversationLoading && !store.conversations.length" class="panel-state">加载中…</div>
              <el-empty v-else-if="!store.conversations.length" :image-size="64" description="暂无会话" />
              <div
                v-for="row in store.conversations"
                :key="row.conversation_id"
                class="panel-item conversation-item"
                @click="openChat(row)"
              >
                <div class="conversation-avatar">{{ peerLetter(row) }}</div>
                <div class="item-main">
                  <div class="item-title">
                    {{ row.peer.name || row.peer.username || row.peer.id }}
                    <el-tag v-if="row.peer.type === 'admin'" size="small" effect="plain">管理员</el-tag>
                    <el-tag v-else size="small" type="info" effect="plain">用户</el-tag>
                  </div>
                  <div class="item-summary">{{ row.last_message?.body || "暂无消息" }}</div>
                </div>
                <div class="conversation-meta">
                  <span v-if="row.last_message">{{ fmtTime(row.last_message.created_at) }}</span>
                  <el-badge v-if="row.unread" :value="row.unread" :max="99" />
                </div>
              </div>
              <el-button
                v-if="store.conversations.length < store.conversationTotal"
                size="small"
                link
                @click="store.loadConversations(false)"
              >
                加载更多
              </el-button>
            </div>
          </el-tab-pane>
        </el-tabs>
      </div>
    </el-popover>

    <MessageChat v-model="chatVisible" />
    <MessageNewChat v-model="newChatVisible" @created="onConversationCreated" />
  </div>
</template>

<script setup lang="ts">
import { ElMessage, ElMessageBox } from "element-plus";
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRouter } from "vue-router";

import { getUserInfoApi } from "@/api/modules/login";
import { type ConversationRow, type NoticeRow, type TodoRow } from "@/api/modules/message-center";
import { wsAdminChannel } from "@/core/ws/channels";
import { getWsClient } from "@/core/ws/client";
import { useWebsocket } from "@/hooks/useWebsocket";
import { useMessageCenterStore } from "@/stores/modules/messageCenter";
import { useAuthStore } from "@/stores/modules/auth";
import { useUserStore } from "@/stores/modules/user";
import { fmtTime } from "@/utils/format";

import MessageChat from "./MessageChat.vue";
import MessageNewChat from "./MessageNewChat.vue";

const router = useRouter();
const userStore = useUserStore();
const authStore = useAuthStore();
const store = useMessageCenterStore();
// 按钮级权限判定（与 v-auth 同源：authStore.authButtonListGet）
const can = (code: string) => authStore.authButtonListGet.includes(code);
type TabKey = "todo" | "notice" | "chat" | "";
const activeTab = ref<TabKey>("");
const chatVisible = ref(false);
const newChatVisible = ref(false);
let wsStarted = false;

const ws = useWebsocket({
  onMessage: frame => {
    void store.handleWsFrame(frame);
  },
  onError: () => {
    /* 连接错误由 WsClient 退避重连；重连成功后在 onStatus 同步 */
  }
});

const ensureAdminID = async (): Promise<string> => {
  if (userStore.userInfo.id) return userStore.userInfo.id;
  try {
    const resp = await getUserInfoApi();
    const d = resp?.data;
    if (d?.id) {
      userStore.setUserInfo({ id: d.id, username: d.username, name: d.name || d.username, avatar: d.avatarUrl });
      return d.id;
    }
  } catch {
    /* 资料获取失败不阻塞消息中心 */
  }
  return "";
};

const startWS = async () => {
  if (wsStarted || !userStore.token) return;
  const adminId = await ensureAdminID();
  if (!adminId) return;
  wsStarted = true;
  try {
    await ws.connect();
    await ws.subscribe(wsAdminChannel(adminId));
  } catch {
    /* 连接终态或被拒：按 hook 状态显示；重新登录后重试 */
  }
};

const stopWS = () => {
  if (!wsStarted) return;
  wsStarted = false;
  ws.close();
};

watch(ws.status, status => {
  if (status === "connected") {
    void store.refreshAfterReconnect();
  }
});

const ensureActiveTab = () => {
  const available = store.summary.available;
  if (activeTab.value && available[activeTab.value]) return;
  activeTab.value = (["todo", "notice", "chat"] as const).find(tab => available[tab]) ?? "";
};

const loadActiveTab = async () => {
  if (activeTab.value === "todo") await store.loadTodos(true);
  else if (activeTab.value === "notice") await store.loadNotices(true);
  else if (activeTab.value === "chat") await store.loadConversations(true);
};

const onPopoverShow = async () => {
  await store.refreshSummary();
  ensureActiveTab();
  await loadActiveTab();
};

watch(() => store.summary.available, ensureActiveTab, { deep: true });

watch(chatVisible, open => {
  if (!open) store.closeConversation();
});

watch(activeTab, async tab => {
  if (!tab || !store.summary.available[tab]) return;
  await loadActiveTab();
});

watch(
  () => userStore.token,
  token => {
    if (token) {
      void startWS();
    } else {
      stopWS();
      store.reset();
    }
  },
  { immediate: true }
);

const onNetworkWake = () => {
  if (navigator.onLine || document.visibilityState === "visible") getWsClient().wake();
};

onMounted(async () => {
  window.addEventListener("online", onNetworkWake);
  document.addEventListener("visibilitychange", onNetworkWake);
  await startWS();
  await store.refreshSummary();
  ensureActiveTab();
});

onBeforeUnmount(() => {
  window.removeEventListener("online", onNetworkWake);
  document.removeEventListener("visibilitychange", onNetworkWake);
  stopWS();
});

const priorityText = (p: string) => ({ high: "高优先", normal: "普通", low: "低优先" })[p] ?? p;
const priorityType = (p: string) => (p === "high" ? "danger" : p === "low" ? "info" : "warning");
const levelText = (l: string) => ({ urgent: "紧急", warning: "提醒", info: "通知" })[l] ?? l;
const levelType = (l: string) => (l === "urgent" ? "danger" : l === "warning" ? "warning" : "info");
const peerLetter = (row: ConversationRow) => (row.peer.name || row.peer.username || "?").trim().charAt(0).toUpperCase();

const navigateRef = async (refType: string, refId: string) => {
  if (!refType) return;
  if (refType === "content.article") {
    await router.push({ path: "/content/articles", query: { article_id: refId } });
  } else if (refType === "message.chat.conversation") {
    chatVisible.value = true;
    await store.openConversation(refId);
  }
};

const onClickNotice = async (row: NoticeRow) => {
  try {
    // 已读推进需 admin.message.notice.read；无权限仅导航不报 403
    if (!row.is_read && can("admin.message.notice.read")) await store.readNotice(row);
    await navigateRef(row.ref_type, row.ref_id);
  } catch {
    /* 网络/权限错误已由 HTTP 拦截器提示 */
  }
};

const goTodo = async (row: TodoRow) => {
  try {
    await navigateRef(row.ref_type, row.ref_id);
  } catch {
    /* 忽略导航失败（路由守卫已提示） */
  }
};

const onCompleteTodo = async (row: TodoRow) => {
  if (store.todoBusy) return;
  try {
    await store.completeTodo(row);
    ElMessage.success("待办已完成");
  } catch {
    /* HTTP 拦截器已提示 */
  }
};

const onCancelTodo = async (row: TodoRow) => {
  if (store.todoBusy) return;
  try {
    await ElMessageBox.confirm(`取消待办「${row.title}」？`, "取消待办", { type: "warning" });
  } catch {
    return; // 用户取消确认
  }
  try {
    await store.cancelTodo(row);
    ElMessage.success("待办已取消");
  } catch {
    /* HTTP 拦截器已提示 */
  }
};

const onReadAll = async () => {
  try {
    await store.readAllNotices();
    ElMessage.success("通知已全部标记为已读");
  } catch {
    /* HTTP 拦截器已提示 */
  }
};

const openChat = async (row: ConversationRow) => {
  chatVisible.value = true;
  await store.openConversation(row.conversation_id);
};

const onConversationCreated = async (conversationId: string) => {
  await store.loadConversations(true);
  await store.refreshSummary();
  chatVisible.value = true;
  await store.openConversation(conversationId);
};
</script>

<style scoped lang="scss">
.message-badge {
  display: inline-flex;
  align-items: center;
}
.message-panel {
  .panel-tools {
    display: flex;
    justify-content: flex-end;
    margin-bottom: 6px;
  }
  .panel-list {
    max-height: 360px;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .panel-state {
    color: var(--el-text-color-secondary);
    font-size: 12px;
    text-align: center;
    padding: 24px 0;
  }
  .panel-item {
    position: relative;
    display: flex;
    gap: 8px;
    padding: 8px;
    border-radius: 6px;
    background: var(--el-fill-color-lighter);
  }
  .notice-item,
  .conversation-item {
    cursor: pointer;
  }
  .notice-item.unread {
    background: var(--el-color-primary-light-9);
  }
  .unread-dot {
    position: absolute;
    top: 12px;
    right: 8px;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--el-color-danger);
  }
  .item-main {
    min-width: 0;
    flex: 1;
  }
  .item-title {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 13px;
    font-weight: 600;
    color: var(--el-text-color-primary);
    word-break: break-word;
  }
  .item-summary {
    margin-top: 3px;
    font-size: 12px;
    color: var(--el-text-color-regular);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .item-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-top: 4px;
    font-size: 11px;
    color: var(--el-text-color-secondary);
  }
  .item-actions {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
  }
  .conversation-avatar {
    width: 30px;
    height: 30px;
    flex: none;
    border-radius: 50%;
    display: flex;
    align-items: center;
    justify-content: center;
    color: #fff;
    font-size: 13px;
    font-weight: 600;
    background: linear-gradient(135deg, #1d6fdc, #0e4cab);
  }
  .conversation-meta {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 4px;
    font-size: 11px;
    color: var(--el-text-color-secondary);
  }
  .tab-count {
    font-style: normal;
    color: var(--el-color-danger);
    font-size: 11px;
    margin-left: 2px;
  }
}
</style>
