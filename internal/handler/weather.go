package handler

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/application"
	"pft.local/codex-pro/internal/domain"
	m "pft.local/codex-pro/internal/middleware"
	"pft.local/codex-pro/internal/platform"
)

// Weather 在升级前检查地址与服务可用性，握手成功后才允许改变共享地区。
func (h Handler) Weather(c *gin.Context) {
	q, ok := query(c, "address")
	raw := q.Get("address")
	address := strings.TrimSpace(raw)
	if !ok {
		return
	}
	if !domain.Address(address) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		m.Fail(c, 40000, "address 最多 128 个字符，不能包含控制字符，数字地址须为六位行政区编码")
		return
	}
	who := caller(c, false)
	status := <-h.Client.GetWeatherStatus(c.Request.Context(), who, &application.Empty{})
	if status.Code != 0 {
		m.Fail(c, 50300, "握手前检查天气服务失败，"+status.Message)
		return
	}
	if !status.Value.GetEnabled() {
		m.Fail(c, 50300, "天气服务未启用，无法建立订阅")
		return
	}
	if !strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
		c.Header("Upgrade", "websocket")
		m.Fail(c, 42600, "需要 WebSocket 握手，请检查 Upgrade 请求头")
		return
	}
	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		slog.Warn("WebSocket 升级握手失败", "request_id", who.ID, "cause", platform.Cause(err))
		return
	}
	c.Set("upgraded", true)
	defer conn.CloseNow()
	session := subscription{conn: conn, who: who, client: h.Client}
	session.run(c.Request.Context(), h.Shutdown, address)
}

// subscription 持有单个升级连接的观察状态，地区由数据服务统一决定。
type subscription struct {
	conn   *websocket.Conn
	who    application.Caller
	client *application.Gateway
	cursor domain.WeatherCursor
}

// run 为单个连接选择一次地区并发送首帧，关闭时等待观察协程退出。
func (s *subscription) run(parent, shutdown context.Context, address string) {
	life, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(shutdown, cancel)
	defer stop()
	ctx := s.conn.CloseRead(life)
	first := <-s.client.SelectWeather(ctx, s.who, &api.SelectWeatherRequest{Address: &address})
	if first.Code != 0 {
		s.write(ctx, first.Code, nil, "首次选择天气地区失败，"+first.Message)
		return
	}
	if !s.push(ctx, first.Value) {
		return
	}
	updates := make(chan *api.Weather, 1)
	done := make(chan struct{})
	go func() { defer close(done); s.client.Follow(ctx, s.who, updates) }()
	defer func() { cancel(); <-done }()
	s.listen(ctx, updates)
}

// write 给每帧设置独立写入期限，慢连接不会长期占用观察资源。
func (s *subscription) write(ctx context.Context, code int, data any, detail string) error {
	call, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	out := m.Body(s.who.ID, code, data)
	if detail != "" {
		out.Message = detail
	}
	if code != 0 {
		slog.Warn("天气订阅结束", "request_id", s.who.ID, "code", code, "reason", out.Message)
	}
	err := wsjson.Write(call, s.conn, out)
	if err != nil && ctx.Err() == nil {
		slog.Warn("天气帧写入失败", "request_id", s.who.ID, "cause", platform.Cause(err))
	}
	return err
}

// push 去掉重复快照并映射为公开数据，失败时通知调用方结束连接。
func (s *subscription) push(ctx context.Context, v *api.Weather) bool {
	if v == nil {
		s.write(ctx, 50300, nil, "天气观察流中断，未能在重连期限内恢复")
		return false
	}
	if !s.cursor.Changed(v.Adcode, v.CrawledAt.AsTime()) {
		return true
	}
	data, ok := view(v)
	if !ok {
		s.write(ctx, 50200, nil, "天气快照校验失败，请检查时间与预报字段")
		return false
	}
	return s.write(ctx, 0, data, "") == nil
}

// listen 串行发送天气更新和心跳，任一写入失败即停止订阅。
func (s *subscription) listen(ctx context.Context, updates <-chan *api.Weather) {
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case v := <-updates:
			if !s.push(ctx, v) {
				return
			}
		case <-ping.C:
			if !s.heartbeat(ctx) {
				return
			}
		}
	}
}

// heartbeat 在限定时间内等待对端确认，识别已失去响应的连接。
func (s *subscription) heartbeat(ctx context.Context) bool {
	deadline, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	err := s.conn.Ping(deadline)
	if err != nil && ctx.Err() == nil {
		slog.Warn("天气心跳未确认", "request_id", s.who.ID, "cause", platform.Cause(err))
	}
	return err == nil
}
