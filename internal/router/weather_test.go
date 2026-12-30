package router_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"codex-pro/internal/config"
	"codex-pro/internal/handler"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
	"codex-pro/internal/router"
	"codex-pro/internal/service"
)

func (c *cache) PublishWeather(_ context.Context, owner, data string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offline || c.data[repository.WeatherLock] != owner {
		return offline
	}
	c.data[repository.WeatherKey] = data
	if c.weatherNotify != nil {
		c.weatherNotify()
	}
	return nil
}

func (c *cache) WatchWeather(ctx context.Context, notify func()) {
	c.mu.Lock()
	c.weatherNotify = notify
	c.mu.Unlock()
	notify()
	<-ctx.Done()
	c.mu.Lock()
	c.weatherNotify = nil
	c.mu.Unlock()
}

type weatherSource struct{ calls atomic.Int32 }

func (*weatherSource) Geocode(_ context.Context, address string) (string, error) {
	if address == "上海市" {
		return "310000", nil
	}
	return "", pkg.Missing
}

func (s *weatherSource) Weather(_ context.Context, code string, now time.Time) (model.Weather, error) {
	s.calls.Add(1)
	return model.Weather{
		Region:       map[string]string{"110000": "北京市", "310000": "上海市"}[code],
		Adcode:       code,
		Temperature:  2,
		TempMax:      5,
		TempMin:      -1,
		Condition:    "晴",
		CrawledAt:    now,
		ReportTime:   now,
		ForecastTime: now,
	}, nil
}

func weatherServer(t *testing.T, f *fixture, source *weatherSource) (string, context.CancelFunc) {
	t.Helper()
	cfg, err := config.Load("../../configs/config.toml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server.Mode = "test"
	ctx, stop := context.WithCancel(t.Context())
	feed := service.NewWeatherFeed(&service.Weather{
		Store:   f.content.Store,
		Cache:   f.cache,
		Timeout: time.Second,
		Source:  source,
	})
	api := handler.API{Weather: &handler.WeatherStream{Context: ctx, Feed: feed}}
	engine, err := router.New(cfg, api, f)
	if err != nil {
		t.Fatal(err)
	}
	f.router = engine
	var wg sync.WaitGroup
	wg.Go(func() { feed.Run(ctx) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wg.Add(1)
		defer wg.Done()
		engine.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		stop()
		server.Close()
		wg.Wait()
	})
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/weather/ws", stop
}

func connectWeather(t *testing.T, endpoint string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 101 || resp.Header.Get("X-Request-Id") == "" {
		t.Fatal("missing upgrade headers")
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

func receiveWeather(t *testing.T, conn *websocket.Conn, code int) model.Weather {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var msg struct {
		Code int
		Data model.Weather
		ID   string `json:"request_id"`
	}
	if err := wsjson.Read(ctx, conn, &msg); err != nil || msg.Code != code || msg.ID == "" {
		t.Fatal(msg, err)
	}
	return msg.Data
}

func TestWeatherWebSocket(t *testing.T) {
	f := setup(t)
	source := new(weatherSource)
	endpoint, stop := weatherServer(t, f, source)
	first := connectWeather(t, endpoint)
	w := receiveWeather(t, first, 0)
	if w.Region != "北京市" || w.Temperature != 2 || w.TempMin != -1 || w.TempMax != 5 || w.Condition != "晴" {
		t.Fatal(w)
	}
	second := connectWeather(t, endpoint+"?address="+url.QueryEscape("上海市"))
	if receiveWeather(t, second, 0).Region != "上海市" || receiveWeather(t, first, 0).Adcode != "310000" {
		t.Fatal("switch was not broadcast")
	}
	// 模拟其他进程刷新唯一的 Redis 键。没有新连接或数据库写入也必须推送。
	raw, _ := f.cache.Get(t.Context(), repository.WeatherKey)
	if strings.Contains(raw, "110000") {
		t.Fatal("old region retained")
	}
	var current struct {
		Weather model.Weather `json:"weather"`
	}
	if err := json.Unmarshal([]byte(raw), &current); err != nil {
		t.Fatal(err)
	}
	current.Weather.CrawledAt = time.Now().Add(10 * time.Minute)
	current.Weather.Temperature = 3
	data, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.cache.Reserve(t.Context(), repository.WeatherLock, "other", time.Second); err != nil || !ok {
		t.Fatal("lock unavailable", err)
	}
	if err = f.cache.PublishWeather(t.Context(), "other", string(data)); err != nil {
		t.Fatal(err)
	}
	if err = f.cache.Remove(t.Context(), repository.WeatherLock, "other"); err != nil {
		t.Fatal(err)
	}
	if receiveWeather(t, first, 0).Temperature != 3 || receiveWeather(t, second, 0).Temperature != 3 {
		t.Fatal("missed redis update")
	}
	stop()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, _, err := first.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("stream not drained", err)
	}
}

func TestWeatherWebSocketValidation(t *testing.T) {
	f := setup(t)
	f.call(t, "GET", "/weather/ws", "", "", 503)
	source := new(weatherSource)
	endpoint, _ := weatherServer(t, f, source)
	for _, q := range []string{"?address=12", "?address=a&address=b", "?address=" + strings.Repeat("a", 129), "?addr=x"} {
		f.call(t, "GET", "/weather/ws"+q, "", "", 400)
		if f.logs[len(f.logs)-1].RawQuery != "" {
			t.Fatal("weather query logged")
		}
	}
	if w := f.request("GET", "/weather/ws", "", ""); w.Code != 426 {
		t.Fatal(w.Code)
	}
	_, resp, err := websocket.Dial(t.Context(), endpoint, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://untrusted.example"}},
	})
	if err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatal("cross-origin handshake accepted", err)
	}
	receiveWeather(t, connectWeather(t, endpoint+"?address=unknown"), 40400)
	if source.calls.Load() != 0 {
		t.Fatal("invalid requests triggered weather refresh")
	}
	for _, query := range []string{"", "?address=110000", "?address=%20", "?address=310000", ""} {
		receiveWeather(t, connectWeather(t, endpoint+query), 0)
	}
	var rows int64
	if err := f.db.Model(&model.Weather{}).Count(&rows).Error; err != nil || rows != 2 || source.calls.Load() != 2 {
		t.Fatal("window not idempotent", rows, err)
	}
	f.cache.mu.Lock()
	f.cache.offline = true
	f.cache.mu.Unlock()
	receiveWeather(t, connectWeather(t, endpoint), 50300)
}
