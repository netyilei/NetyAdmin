// audit_meta.go：请求级审计元数据上下文传递（登录审计事件携带 ip/ua/
// request_id/trace_id——handler 注入 ctx，Service 发布事件时读回；审计 #35）。
package application

import "context"

// RequestMeta 是请求级审计元数据（登录审计事件字段）。
type RequestMeta struct {
	IP        string
	UserAgent string
	RequestID string
	TraceID   string
}

type requestMetaKey struct{}

// WithRequestMeta 注入请求元数据（登录 handler 调用；返回派生 ctx）。
func WithRequestMeta(ctx context.Context, m RequestMeta) context.Context {
	return context.WithValue(ctx, requestMetaKey{}, m)
}

func requestMetaOf(ctx context.Context) RequestMeta {
	m, _ := ctx.Value(requestMetaKey{}).(RequestMeta)
	return m
}
