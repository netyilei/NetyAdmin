// Package events 是 storage 的事件 topic 唯一封装。
// 存储配置变更事件（配置增删改/切默认→各节点驱动缓存失效；DomainBroadcast）。
package events

// TopicConfigChanged 是存储配置变更事件（DomainBroadcast——订阅方清进程内
// 驱动缓存；广播丢失时由驱动缓存 TTL 兜底）。
// 命名守 Bus 域 topic 4 段约束：domain.<module>.<topic>.<verb>。
const TopicConfigChanged = "domain.storage.config.changed"
