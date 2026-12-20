import { defineStore } from "pinia";
import { computed, ref } from "vue";

import {
  MESSAGE_KIND_PREFIX,
  messageCenterApi,
  type CenterSummary,
  type ChatMessageRow,
  type ConversationRow,
  type NoticeRow,
  type TodoRow,
  type WsBusinessMessage,
  type WsFrame
} from "@/api/modules/message-center";

const PAGE_SIZE = 20;
const MESSAGE_PAGE_SIZE = 30;
/** WS 帧合并去抖窗口（ms）——突发多帧合并为一次刷新（审计 #40）。 */
const FRAME_COALESCE_MS = 120;

const defaultSummary = (): CenterSummary => ({
  notice_unread: 0,
  todo_open: 0,
  chat_unread: 0,
  total: 0,
  available: { notice: false, todo: false, chat: false }
});

type CenterKind = "notice" | "todo" | "chat";

export const useMessageCenterStore = defineStore("message-center", () => {
  const summary = ref<CenterSummary>(defaultSummary());
  const summaryLoaded = ref(false);
  const summaryError = ref(false);

  const notices = ref<NoticeRow[]>([]);
  const noticeTotal = ref(0);
  const noticePage = ref(0);
  const noticeLoading = ref(false);
  const noticeError = ref(false);

  const todos = ref<TodoRow[]>([]);
  const todoTotal = ref(0);
  const todoPage = ref(0);
  const todoLoading = ref(false);
  const todoError = ref(false);
  const todoBusy = ref("");

  const conversations = ref<ConversationRow[]>([]);
  const conversationTotal = ref(0);
  const conversationPage = ref(0);
  const conversationLoading = ref(false);
  const conversationError = ref(false);

  const activeConversationId = ref("");
  const messages = ref<ChatMessageRow[]>([]);
  const messagesLoading = ref(false);
  const messagesError = ref(false);
  const hasMoreMessages = ref(false);

  // —— 并发控制（闭包状态，不进响应式）——
  // summary 单飞 + 在途期间的刷新请求置 stale（完成后补一次）；各列表用请求
  // 序号丢弃过期响应（后发先至不覆盖）；WS 帧按 kind 合并去抖（审计 #40）。
  let summaryRunning = false;
  let summaryStale = false;
  let noticeSeq = 0;
  let todoSeq = 0;
  let conversationSeq = 0;
  let messagesSeq = 0;
  const pendingKinds = new Set<CenterKind>();
  let flushTimer: ReturnType<typeof setTimeout> | null = null;

  const seenEventIds = new Set<string>();
  let pendingSendConvId = "";
  let pendingSendBody = "";
  let pendingSendId = "";

  const badgeTotal = computed(() => summary.value.total);
  const activeConversation = computed(
    () => conversations.value.find(c => c.conversation_id === activeConversationId.value) ?? null
  );

  const rememberEvent = (id?: string): boolean => {
    if (!id) return false;
    if (seenEventIds.has(id)) return true;
    seenEventIds.add(id);
    if (seenEventIds.size > 1000) {
      const oldest = seenEventIds.values().next().value;
      if (oldest) seenEventIds.delete(oldest);
    }
    return false;
  };

  /** summary 刷新（单飞：在途时新请求置 stale，完成后补刷一次）。 */
  const refreshSummary = async (): Promise<void> => {
    if (summaryRunning) {
      summaryStale = true;
      return;
    }
    summaryRunning = true;
    try {
      do {
        summaryStale = false;
        try {
          const { data } = await messageCenterApi.summary();
          summary.value = data;
          summaryLoaded.value = true;
          summaryError.value = false;
        } catch {
          summaryError.value = true;
        }
      } while (summaryStale);
    } finally {
      summaryRunning = false;
    }
  };

  const loadNotices = async (reset = true): Promise<void> => {
    const seq = ++noticeSeq;
    noticeLoading.value = true;
    noticeError.value = false;
    try {
      const next = reset ? 1 : noticePage.value + 1;
      const { data } = await messageCenterApi.listNotices(next, PAGE_SIZE);
      if (seq !== noticeSeq) return; // 过期响应（被更新的请求取代）丢弃
      notices.value = reset ? data.list : [...notices.value, ...data.list];
      noticeTotal.value = data.total;
      noticePage.value = next;
    } catch {
      if (seq === noticeSeq) noticeError.value = true;
    } finally {
      if (seq === noticeSeq) noticeLoading.value = false;
    }
  };

  const loadTodos = async (reset = true): Promise<void> => {
    const seq = ++todoSeq;
    todoLoading.value = true;
    todoError.value = false;
    try {
      const next = reset ? 1 : todoPage.value + 1;
      const { data } = await messageCenterApi.listTodos("open", next, PAGE_SIZE);
      if (seq !== todoSeq) return;
      todos.value = reset ? data.list : [...todos.value, ...data.list];
      todoTotal.value = data.total;
      todoPage.value = next;
    } catch {
      if (seq === todoSeq) todoError.value = true;
    } finally {
      if (seq === todoSeq) todoLoading.value = false;
    }
  };

  const loadConversations = async (reset = true): Promise<void> => {
    const seq = ++conversationSeq;
    conversationLoading.value = true;
    conversationError.value = false;
    try {
      const next = reset ? 1 : conversationPage.value + 1;
      const { data } = await messageCenterApi.listConversations(next, PAGE_SIZE);
      if (seq !== conversationSeq) return;
      conversations.value = reset ? data.list : [...conversations.value, ...data.list];
      conversationTotal.value = data.total;
      conversationPage.value = next;
    } catch {
      if (seq === conversationSeq) conversationError.value = true;
    } finally {
      if (seq === conversationSeq) conversationLoading.value = false;
    }
  };

  /**
   * 加载当前会话消息（before_seq 游标：older=false 最新页，true 取更早一页）。
   * 请求序号 + 活跃会话校验：切会话后过期响应丢弃（审计 #13）。
   */
  const loadActiveMessages = async (older = false): Promise<boolean> => {
    const convId = activeConversationId.value;
    if (!convId) return false;
    const seq = ++messagesSeq;
    const before = older ? (messages.value[0]?.seq ?? 0) : 0;
    messagesLoading.value = true;
    messagesError.value = false;
    try {
      const { data } = await messageCenterApi.listMessages(convId, before, MESSAGE_PAGE_SIZE);
      if (seq !== messagesSeq || activeConversationId.value !== convId) return false;
      if (older) {
        const seen = new Set(messages.value.map(m => m.id));
        messages.value = [...data.messages.filter(m => !seen.has(m.id)), ...messages.value];
      } else {
        messages.value = data.messages;
      }
      hasMoreMessages.value = data.has_more;
      return true;
    } catch {
      if (seq === messagesSeq && activeConversationId.value === convId) messagesError.value = true;
      return false;
    } finally {
      if (seq === messagesSeq) messagesLoading.value = false;
    }
  };

  const openConversation = async (conversationId: string): Promise<void> => {
    activeConversationId.value = conversationId;
    messagesSeq++; // 作废上一会话在途请求
    messages.value = [];
    messagesError.value = false;
    messagesLoading.value = false;
    hasMoreMessages.value = false;
    const ok = await loadActiveMessages(false);
    if (ok && activeConversationId.value === conversationId) await markConversationRead(conversationId);
  };

  const closeConversation = (): void => {
    activeConversationId.value = "";
    messagesSeq++;
    messages.value = [];
    messagesError.value = false;
    messagesLoading.value = false;
    hasMoreMessages.value = false;
    pendingSendConvId = "";
    pendingSendBody = "";
    pendingSendId = "";
  };

  const markConversationRead = async (conversationId: string): Promise<void> => {
    if (activeConversationId.value !== conversationId) return;
    const conv = conversations.value.find(c => c.conversation_id === conversationId);
    const lastSeq = messages.value.length ? messages.value[messages.value.length - 1].seq : (conv?.last_message?.seq ?? 0);
    if (lastSeq > 0 && (conv?.unread ?? 0) > 0) {
      try {
        await messageCenterApi.markRead(conversationId, lastSeq);
        if (conv) conv.unread = 0;
        await refreshSummary();
      } catch {
        /* 已读推进失败不阻塞聊天；刷新后重试 */
      }
    }
  };

  const sendMessage = async (body: string): Promise<void> => {
    const convId = activeConversationId.value;
    if (!convId) return;
    const reuse = pendingSendConvId === convId && pendingSendBody === body && pendingSendId !== "";
    const clientMsgId = reuse ? pendingSendId : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
    pendingSendConvId = convId;
    pendingSendBody = body;
    pendingSendId = clientMsgId;
    await messageCenterApi.sendMessage(convId, clientMsgId, body);
    pendingSendConvId = "";
    pendingSendBody = "";
    pendingSendId = "";
    if (activeConversationId.value === convId) {
      const ok = await loadActiveMessages(false);
      if (ok && activeConversationId.value === convId) await markConversationRead(convId);
    }
    await loadConversations(true);
    await refreshSummary();
  };

  const readNotice = async (row: NoticeRow): Promise<void> => {
    if (!row.is_read) {
      await messageCenterApi.readNotice(row.id);
      row.is_read = true;
      row.read_at = new Date().toISOString();
      summary.value.notice_unread = Math.max(0, summary.value.notice_unread - 1);
      summary.value.total = Math.max(0, summary.value.total - 1);
    }
  };

  const readAllNotices = async (): Promise<void> => {
    await messageCenterApi.readAllNotices();
    notices.value.forEach(n => {
      n.is_read = true;
      if (!n.read_at) n.read_at = new Date().toISOString();
    });
    await refreshSummary();
  };

  const completeTodo = async (row: TodoRow): Promise<void> => {
    if (todoBusy.value) return;
    todoBusy.value = row.id;
    try {
      await messageCenterApi.completeTodo(row.id);
      todos.value = todos.value.filter(t => t.id !== row.id);
      todoTotal.value = Math.max(0, todoTotal.value - 1);
      await refreshSummary();
    } finally {
      todoBusy.value = "";
    }
  };

  const cancelTodo = async (row: TodoRow): Promise<void> => {
    if (todoBusy.value) return;
    todoBusy.value = row.id;
    try {
      await messageCenterApi.cancelTodo(row.id);
      todos.value = todos.value.filter(t => t.id !== row.id);
      todoTotal.value = Math.max(0, todoTotal.value - 1);
      await refreshSummary();
    } finally {
      todoBusy.value = "";
    }
  };

  const refreshAfterReconnect = async (): Promise<void> => {
    await refreshSummary();
    await Promise.all([loadNotices(true), loadTodos(true), loadConversations(true)]);
    const convId = activeConversationId.value;
    if (convId) {
      const ok = await loadActiveMessages(false);
      if (ok && activeConversationId.value === convId) await markConversationRead(convId);
    }
  };

  /** 合并去抖后的帧刷新：一次 summary + 每类至多一次列表/消息刷新。 */
  const flushFrames = async (): Promise<void> => {
    flushTimer = null;
    const kinds = new Set(pendingKinds);
    pendingKinds.clear();
    if (!kinds.size) return;
    await refreshSummary();
    if (kinds.has("notice")) await loadNotices(true);
    if (kinds.has("todo")) await loadTodos(true);
    if (kinds.has("chat")) {
      await loadConversations(true);
      const convId = activeConversationId.value;
      if (convId) {
        const ok = await loadActiveMessages(false);
        if (ok && activeConversationId.value === convId) await markConversationRead(convId);
      }
    }
  };

  const handleWsFrame = (frame: WsFrame): void => {
    if (frame?.type !== "message") return;
    if (rememberEvent(frame.id)) return;
    const msg = frame.payload as WsBusinessMessage | undefined;
    const kind = msg?.kind ?? "";
    let k: CenterKind | "" = "";
    if (kind.startsWith(MESSAGE_KIND_PREFIX.notice)) k = "notice";
    else if (kind.startsWith(MESSAGE_KIND_PREFIX.todo)) k = "todo";
    else if (kind.startsWith(MESSAGE_KIND_PREFIX.chat)) k = "chat";
    if (!k) return;
    pendingKinds.add(k);
    if (flushTimer) return; // 窗口内已有待执行刷新——合并
    flushTimer = setTimeout(() => {
      void flushFrames();
    }, FRAME_COALESCE_MS);
  };

  const reset = (): void => {
    summary.value = defaultSummary();
    summaryLoaded.value = false;
    summaryError.value = false;
    notices.value = [];
    todos.value = [];
    conversations.value = [];
    activeConversationId.value = "";
    messages.value = [];
    noticeError.value = false;
    todoError.value = false;
    conversationError.value = false;
    messagesError.value = false;
    hasMoreMessages.value = false;
    // 作废在途请求与合并队列
    noticeSeq++;
    todoSeq++;
    conversationSeq++;
    messagesSeq++;
    pendingKinds.clear();
    if (flushTimer) {
      clearTimeout(flushTimer);
      flushTimer = null;
    }
    seenEventIds.clear();
    pendingSendConvId = "";
    pendingSendBody = "";
    pendingSendId = "";
  };

  return {
    summary,
    summaryLoaded,
    summaryError,
    badgeTotal,
    notices,
    noticeTotal,
    noticePage,
    noticeLoading,
    noticeError,
    todos,
    todoTotal,
    todoPage,
    todoLoading,
    todoError,
    todoBusy,
    conversations,
    conversationTotal,
    conversationPage,
    conversationLoading,
    conversationError,
    activeConversationId,
    activeConversation,
    messages,
    messagesLoading,
    messagesError,
    hasMoreMessages,
    PAGE_SIZE,
    refreshSummary,
    loadNotices,
    loadTodos,
    loadConversations,
    loadActiveMessages,
    openConversation,
    closeConversation,
    markConversationRead,
    sendMessage,
    readNotice,
    readAllNotices,
    completeTodo,
    cancelTodo,
    refreshAfterReconnect,
    handleWsFrame,
    reset
  };
});
