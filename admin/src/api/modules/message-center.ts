import http from "@/api";

/** 消息中心内置 WS kind（与后端 internal/modules/message/api/ws 对齐）。 */
export const MESSAGE_KIND_PREFIX = {
  notice: "message.notice.",
  todo: "message.todo.",
  chat: "message.chat."
} as const;

export const MESSAGE_KINDS = {
  NoticeCreated: "message.notice.created",
  TodoCreated: "message.todo.created",
  TodoUpdated: "message.todo.updated",
  ChatMessageCreated: "message.chat.message.created",
  CommandInvoke: "realtime.command.invoke"
} as const;

export interface CenterRef {
  type: string;
  id?: string;
}

export interface WsBusinessMessage<T = unknown> {
  kind: string;
  id?: string;
  data?: T;
  ref?: CenterRef;
}

export interface WsFrame {
  id?: string;
  type?: string;
  payload?: unknown;
}

export interface NoticeEventData {
  title: string;
  summary: string;
  level: string;
}

export interface TodoEventData {
  title: string;
  status: string;
  priority: string;
  due_at: string | null;
  version: number;
}

export interface ChatMessageEventData {
  conversation_id: string;
  seq: number;
  sender: { type: string; id: string };
  content_type: string;
  body: string;
  client_msg_id: string;
  created_at: string;
}

export interface CommandEventData {
  name: string;
  params?: Record<string, unknown>;
  expires_at?: string;
}

export interface CenterSummary {
  notice_unread: number;
  todo_open: number;
  chat_unread: number;
  total: number;
  available: { notice: boolean; todo: boolean; chat: boolean };
}

export interface NoticeRow {
  id: string;
  title: string;
  summary: string;
  level: "info" | "warning" | "urgent" | string;
  ref_type: string;
  ref_id: string;
  source_module: string;
  source_id: string;
  is_read: boolean;
  read_at: string | null;
  created_at: string;
}

export interface TodoRow {
  id: string;
  title: string;
  description: string;
  status: "open" | "done" | "cancelled" | string;
  priority: "low" | "normal" | "high" | string;
  due_at: string | null;
  ref_type: string;
  ref_id: string;
  source_module: string;
  source_id: string;
  version: number;
  completed_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface ChatPeer {
  type: "admin" | "user" | string;
  id: string;
  username: string;
  name: string;
  avatar_url: string;
}

export interface ChatMessageRow {
  id: string;
  conversation_id: string;
  seq: number;
  sender_type: "admin" | "user" | string;
  sender_id: string;
  client_msg_id: string;
  content_type: string;
  body: string;
  created_at: string;
}

export interface ConversationRow {
  conversation_id: string;
  peer: ChatPeer;
  last_message: ChatMessageRow | null;
  unread: number;
  created_at: string;
  updated_at: string;
}

/** 聊天历史游标分页响应（before_seq 向更早翻页；messages 按 seq 升序；审计 #26）。 */
export interface ChatMessagePage {
  messages: ChatMessageRow[];
  has_more: boolean;
  next_before_seq: number;
}

export const messageCenterApi = {
  summary: () => http.get<CenterSummary>("/admin/v1/message/center/summary"),

  listNotices: (page: number, pageSize: number) => http.page<NoticeRow>("/admin/v1/message/notices", page, pageSize),
  readNotice: (id: string) => http.post(`/admin/v1/message/notices/${id}/read`),
  readAllNotices: () => http.post<{ marked: number }>("/admin/v1/message/notices/read-all"),

  listTodos: (status: string, page: number, pageSize: number) =>
    http.page<TodoRow>("/admin/v1/message/todos", page, pageSize, { status }),
  completeTodo: (id: string) => http.post<TodoRow>(`/admin/v1/message/todos/${id}/complete`),
  cancelTodo: (id: string) => http.post<TodoRow>(`/admin/v1/message/todos/${id}/cancel`),

  listConversations: (page: number, pageSize: number) =>
    http.page<ConversationRow>("/admin/v1/message/chat/conversations", page, pageSize),
  ensureConversation: (peerType: string, peerId: string) =>
    http.post<{ conversation_id: string }>("/admin/v1/message/chat/conversations", {
      peer_type: peerType,
      peer_id: peerId
    }),
  // before_seq 游标翻页（0/缺省=最新页；响应 {messages,has_more,next_before_seq}）
  listMessages: (conversationId: string, beforeSeq = 0, pageSize = 30) => {
    const qs = new URLSearchParams({ page_size: String(pageSize) });
    if (beforeSeq > 0) qs.set("before_seq", String(beforeSeq));
    return http.get<ChatMessagePage>(`/admin/v1/message/chat/conversations/${conversationId}/messages?${qs.toString()}`);
  },
  sendMessage: (conversationId: string, clientMsgId: string, body: string) =>
    http.post<ChatMessageRow>(`/admin/v1/message/chat/conversations/${conversationId}/messages`, {
      client_msg_id: clientMsgId,
      content_type: "text",
      body
    }),
  markRead: (conversationId: string, lastReadSeq: number) =>
    http.post(`/admin/v1/message/chat/conversations/${conversationId}/read`, { last_read_seq: lastReadSeq })
};
