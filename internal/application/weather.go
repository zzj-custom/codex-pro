package application

import (
	"context"
	"log/slog"
	"time"

	"pft.local/codex-pro/api"
)

// Follow 维护天气观察流，断线重连只恢复观察，不重新选择当前地区。
func (g *Gateway) Follow(ctx context.Context, who Caller, updates chan *api.Weather) {
	defer close(updates)
	delay := time.Second
	until := time.Now().Add(30 * time.Second)
	for ctx.Err() == nil && time.Now().Before(until) {
		if g.observe(ctx, who, updates, time.Until(until)) {
			until = time.Now().Add(30 * time.Second)
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(delay, time.Until(until))):
		}
		delay = min(8*time.Second, delay*2)
	}
}

// observe 接收一条观察流的快照，在调用方取消或上游退出时释放流。
func (g *Gateway) observe(parent context.Context, who Caller, updates chan *api.Weather, budget time.Duration) bool {
	ctx, end := context.WithCancel(parent)
	defer end()
	timer := time.AfterFunc(budget, end)
	defer timer.Stop()
	stream, err := g.Watch(ctx, who)
	if err != nil {
		if parent.Err() == nil {
			slog.Warn("建立天气观察流失败", "request_id", who.ID, "code", g.ErrorCode(err))
		}
		return false
	}
	received := false
	for {
		row, err := stream.Recv()
		if err != nil {
			if parent.Err() == nil {
				slog.Warn("天气观察流中断，准备重连", "request_id", who.ID, "code", g.ErrorCode(err), "received", received)
			}
			return received
		}
		if !received {
			timer.Stop()
			received = true
		}
		select {
		case <-updates:
		default:
		}
		updates <- row
	}
}
