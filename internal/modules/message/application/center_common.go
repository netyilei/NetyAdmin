// center_common.go：消息中心子域共享的推送/时钟/ID 依赖与事件发送 helper。
package application

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/domain"
	realtimeapi "github.com/netyilei/netyadmin/internal/modules/realtime/api"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api/channels"
)

// Publisher 是 realtime.Publisher 的应用层消费接口（realtime 可选；nil=仅存库）。
type Publisher interface {
	Publish(ctx context.Context, channel string, msg realtimeapi.Message) (eventID string, err error)
}

type centerBase struct {
	pub  Publisher
	log  *slog.Logger
	now  func() time.Time
	ulid func() string
}

func newCenterBase(log *slog.Logger) centerBase {
	return centerBase{
		log:  log,
		now:  time.Now,
		ulid: func() string { return primitives.NewULID(primitives.SystemClock{}) },
	}
}

func (b *centerBase) setPublisher(p Publisher) { b.pub = p }

func recipientChannel(t int16, id string) string {
	switch t {
	case domain.RecipientAdmin:
		return channels.Admin(id)
	case domain.RecipientUser:
		return channels.User(id)
	default:
		return ""
	}
}

func realtimeRefOf(ref *api.Ref) *realtimeapi.Ref {
	if ref == nil || ref.Type == "" {
		return nil
	}
	return &realtimeapi.Ref{Type: ref.Type, ID: ref.ID}
}

// publishBusiness 推送 WS 业务消息；失败只记错误日志（DB 已落库，客户端靠 HTTP 补齐）。
func (b *centerBase) publishBusiness(ctx context.Context, channel, kind, businessID string, data any, ref *api.Ref) {
	if b.pub == nil || channel == "" {
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		if b.log != nil {
			b.log.Warn("message: ws payload encode failed", "kind", kind, "err", err)
		}
		return
	}
	eventID, err := b.pub.Publish(ctx, channel, realtimeapi.Message{
		Kind: kind, ID: businessID, Data: raw, Ref: realtimeRefOf(ref),
	})
	if err != nil && b.log != nil {
		b.log.Warn("message: ws publish failed", "kind", kind, "event_id", eventID, "channel", channel, "err", err)
	}
}
