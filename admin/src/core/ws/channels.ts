// WS 频道构造 TS 镜像（后端唯一源 internal/modules/realtime/api/channels）。
// 业务代码统一调用这些构造函数，禁止手写频道拼接字符串。
export function wsAdminChannel(id: string): string {
  return ["admin", id].join(":");
}

export function wsUserChannel(id: string): string {
  return ["user", id].join(":");
}

export function wsAppChannel(appId: string, name: string): string {
  return ["app", appId, name].join(":");
}

export function wsTopicChannel(name: string): string {
  return ["topic", name].join(":");
}
