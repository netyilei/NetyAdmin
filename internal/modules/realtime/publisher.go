// publisher.go：realtime.Publisher 端口实现（ws-protocol §3.1/§3.2）。
// 服务端业务模块推送只经此端口：单机本地 surface 投递；多机 Redis 广播（失败
// fail-closed，禁止 multi 本地回退）；保留两级 ACL、频道序号、广播限速与指标。
package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/observability"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/kernel/state/coordination"
	kernsession "github.com/netyilei/netyadmin/internal/kernel/state/session"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api/channels"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api/keys"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api/protocol"
)

type publishFn func(ctx context.Context, redisChannel string, frame []byte) error

const (
	publisherDefaultFrameBytes = 64 * 1024
	publisherDefaultRatePerSec = 100
	publisherStateMax          = 4096
)

type pubSeqState struct {
	val int64
	at  time.Time
}

type pubRateWindow struct {
	window int64
	count  int
}

type publisher struct {
	root          string
	topology      kernsession.Topology
	publish       publishFn
	maxFrameBytes int64
	ratePerSec    int
	coord         *coordination.Coordination
	logger        *slog.Logger

	mu    sync.Mutex
	local []func(channel string, frame []byte)

	stateMu sync.Mutex
	seqs    map[string]pubSeqState
	rate    map[string]*pubRateWindow

	metricsMu sync.Mutex
	metrics   *observability.Metrics
}

func newPublisher(root string, topology kernsession.Topology, publish publishFn,
	maxFrameBytes int64, ratePerSec int, coord *coordination.Coordination, logger *slog.Logger) *publisher {
	if maxFrameBytes <= 0 {
		maxFrameBytes = publisherDefaultFrameBytes // ws-protocol §6 规范基线
	}
	if ratePerSec <= 0 {
		ratePerSec = publisherDefaultRatePerSec // 与 Surface 10×MessageRatePerSec 基线一致
	}
	return &publisher{
		root: root, topology: topology, publish: publish, maxFrameBytes: maxFrameBytes,
		ratePerSec: ratePerSec, coord: coord, logger: logger,
		seqs: map[string]pubSeqState{}, rate: map[string]*pubRateWindow{},
	}
}

func (p *publisher) setMetrics(m *observability.Metrics) {
	if m == nil {
		return
	}
	p.metricsMu.Lock()
	p.metrics = m
	p.metricsMu.Unlock()
}

func (p *publisher) dropped(reason string) {
	p.metricsMu.Lock()
	m := p.metrics
	p.metricsMu.Unlock()
	if m != nil {
		m.RealtimeDropped.WithLabelValues("publisher", reason).Inc()
	}
}

// addLocal 注册一个 surface 的本地投递出口（模块生命周期内只增不删）。
func (p *publisher) addLocal(deliver func(channel string, frame []byte)) {
	if deliver == nil {
		return
	}
	p.mu.Lock()
	p.local = append(p.local, deliver)
	p.mu.Unlock()
}

func (p *publisher) localDeliver(channel string, frame []byte) {
	p.mu.Lock()
	fns := append([]func(string, []byte){}, p.local...)
	p.mu.Unlock()
	for _, fn := range fns {
		fn(channel, frame)
	}
}

// nextSeq 推进频道序号（protocol.Envelope.seq）：Redis 协调面与入站消息共用
// 同一 Redis 计数器（na:{env}:realtime:seq:<channel>）；single 无协调面用进程内计数。
func (p *publisher) nextSeq(ctx context.Context, channel string) (int64, error) {
	if p.coord != nil {
		return p.coord.IncrSequence(ctx, keys.Seq(channel), keys.SeqTTL)
	}
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	now := time.Now()
	if len(p.seqs) >= publisherStateMax {
		for ch, st := range p.seqs {
			if now.Sub(st.at) > keys.SeqTTL {
				delete(p.seqs, ch)
			}
		}
		// 硬上限：过期清扫后仍满 → 淘汰最旧（不淘汰会无界增长，审计 #50）。
		for len(p.seqs) >= publisherStateMax {
			oldestCh, oldestAt := "", time.Time{}
			for ch, st := range p.seqs {
				if oldestCh == "" || st.at.Before(oldestAt) {
					oldestCh, oldestAt = ch, st.at
				}
			}
			delete(p.seqs, oldestCh)
		}
	}
	st := p.seqs[channel]
	st.val++
	st.at = now
	p.seqs[channel] = st
	return st.val, nil
}

// allowBroadcast 是服务端广播每频道固定窗口限速（与 Surface 同语义：超限丢弃计数）。
func (p *publisher) allowBroadcast(channel string) bool {
	nowSec := time.Now().Unix()
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	r, ok := p.rate[channel]
	if !ok || nowSec != r.window {
		if !ok && len(p.rate) >= publisherStateMax {
			for ch, rw := range p.rate {
				if nowSec-rw.window > 2 {
					delete(p.rate, ch)
				}
			}
			// 硬上限：过期清扫后仍满 → 淘汰最旧窗口（不淘汰会无界增长，审计 #50）。
			for len(p.rate) >= publisherStateMax {
				oldestCh, oldestWindow := "", int64(1<<62)
				for ch, rw := range p.rate {
					if rw.window < oldestWindow {
						oldestCh, oldestWindow = ch, rw.window
					}
				}
				delete(p.rate, oldestCh)
			}
		}
		p.rate[channel] = &pubRateWindow{window: nowSec, count: 1}
		return true
	}
	r.count++
	return r.count <= p.ratePerSec
}

// Publish 实现 api.Publisher。
func (p *publisher) Publish(ctx context.Context, channel string, msg api.Message) (string, error) {
	if !channels.Valid(channel) {
		return "", fmt.Errorf("%w: invalid channel", api.ErrInvalidMessage)
	}
	norm, err := msg.Normalize()
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(norm)
	if err != nil {
		return "", fmt.Errorf("%w: payload encode: %v", api.ErrInvalidMessage, err)
	}
	// 先校验帧长（载荷已超限直接拒绝——不消耗广播速率/频道序号，审计 #50）。
	if int64(len(payload)) > p.maxFrameBytes {
		return "", fmt.Errorf("%w: frame exceeds max_frame_bytes", api.ErrInvalidMessage)
	}
	if !p.allowBroadcast(channel) {
		p.dropped("broadcast_rate")
		return "", fmt.Errorf("%w: broadcast rate exceeded", api.ErrPublishFailed)
	}
	seq, err := p.nextSeq(ctx, channel)
	if err != nil {
		p.dropped("seq_unavailable")
		return "", fmt.Errorf("%w: seq unavailable: %v", api.ErrPublishFailed, err)
	}
	env := protocol.New(protocol.TypeMessage)
	env.ID = primitives.NewULID(primitives.SystemClock{})
	env.Channel = channel
	env.SchemaVersion = norm.SchemaVersion
	env.Payload = payload
	env.Seq = seq
	frame, err := env.Marshal()
	if err != nil {
		return "", fmt.Errorf("%w: frame encode: %v", api.ErrInvalidMessage, err)
	}
	if int64(len(frame)) > p.maxFrameBytes {
		return "", fmt.Errorf("%w: frame exceeds max_frame_bytes", api.ErrInvalidMessage)
	}
	if p.topology == kernsession.TopologyMulti {
		if p.publish == nil {
			return "", fmt.Errorf("%w: redis unavailable", api.ErrPublishFailed)
		}
		if err := p.publish(ctx, broadcastPrefix(p.root)+channel, frame); err != nil {
			p.dropped("broadcast_failed")
			if p.logger != nil {
				p.logger.Warn("realtime: publisher broadcast failed",
					"channel", channel, "kind", norm.Kind, "event_id", env.ID, "err", err)
			}
			return env.ID, fmt.Errorf("%w: %v", api.ErrPublishFailed, err)
		}
		return env.ID, nil
	}
	p.localDeliver(channel, frame)
	return env.ID, nil
}
