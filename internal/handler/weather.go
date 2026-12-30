package handler

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"

	"codex-pro/internal/crawler"
	"codex-pro/internal/pkg"
	"codex-pro/internal/service"
)

var numericAddress = regexp.MustCompile(`^[0-9]+$`)

type WeatherStream struct {
	Context context.Context
	Feed    *service.WeatherFeed
	Origins []string
}

func (s *WeatherStream) Serve(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	address := strings.TrimSpace(q.Get("address"))
	if err != nil || len(q) > 1 || len(q) == 1 && len(q["address"]) != 1 ||
		!utf8.ValidString(address) || utf8.RuneCountInString(address) > 128 ||
		strings.IndexFunc(address, unicode.IsControl) >= 0 ||
		numericAddress.MatchString(address) && !crawler.ValidAdcode(address) {
		pkg.Reply(c, nil, pkg.BadInput)
		return
	}
	if s == nil || s.Feed == nil || s.Context.Err() != nil {
		pkg.Reply(c, nil, pkg.WeatherUnavailable)
		return
	}
	// 完成握手和来源校验后才允许改变地区，普通 HTTP 请求不会触发采集。
	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{OriginPatterns: s.Origins})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	// 升级后由工作进程控制生命周期。只接受控制帧，断开连接会取消正在进行的上游请求。
	ctx := conn.CloseRead(s.Context)
	id := c.GetString("request_id")
	write := func(data any, problem *pkg.Problem) error {
		send, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		return wsjson.Write(send, conn, gin.H{"code": problem.Code, "message": problem.Message, "data": data, "request_id": id})
	}
	last, err := s.Feed.Weather.Select(ctx, address)
	if err != nil {
		var p *pkg.Problem
		if !errors.As(err, &p) {
			p = pkg.Internal
		}
		c.Set("error", p.Message)
		if write(nil, p) == nil {
			conn.Close(websocket.StatusNormalClosure, "")
		}
		return
	}
	updates, unsubscribe := s.Feed.Subscribe()
	defer unsubscribe()
	ok := &pkg.Problem{Message: "ok"}
	if write(last, ok) != nil {
		return
	}
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			ping, stop := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(ping)
			stop()
			if err != nil {
				return
			}
		case w := <-updates:
			if w.Adcode == last.Adcode && w.CrawledAt.Equal(last.CrawledAt) {
				continue
			}
			if write(w, ok) != nil {
				return
			}
			last = w
		}
	}
}
