package router_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"codex-pro/internal/config"
	"codex-pro/internal/handler"
	"codex-pro/internal/model"
	"codex-pro/internal/repository"
	"codex-pro/internal/router"
	"codex-pro/internal/service"
)

// 每个用例持有独立的 SQLite 内存库，复用真实 GORM 查询和事务。
// 限制为一个连接，避免 SQLite 为不同连接创建互不相干的 :memory: 数据库。
type fixture struct {
	router  http.Handler
	db      *gorm.DB
	content *service.Content
	cache   *cache
	mail    *mail
	logs    []model.RequestLog
	mu      sync.Mutex
}

func (f *fixture) Push(row model.RequestLog) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, row)
}

type mail struct {
	code string
	err  error
}

func (m *mail) Send(_ context.Context, _, code string, _ time.Duration) error {
	m.code = code
	return m.err
}

// 模拟 Redis 的 SET NX 和按值删除。通过 offline 标志注入读写故障。
type cache struct {
	weatherNotify func()
	mu            sync.Mutex
	data          map[string]string
	offline       bool
}

var offline = errors.New("offline")

func (c *cache) Get(_ context.Context, k string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offline {
		return "", offline
	}
	return c.data[k], nil
}

func (c *cache) Set(_ context.Context, k, v string, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offline {
		return offline
	}
	c.data[k] = v
	return nil
}

func (c *cache) Reserve(_ context.Context, k, v string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offline {
		return false, offline
	}
	if c.data[k] != "" {
		return false, nil
	}
	c.data[k] = v
	return true, nil
}

func (c *cache) Remove(_ context.Context, k, v string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offline {
		return offline
	}
	if c.data[k] == v {
		delete(c.data, k)
	}
	return nil
}

func (c *cache) Increment(context.Context, string, time.Duration) error { return nil }

func setup(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("APP_JWT_SECRET", strings.Repeat("s", 32))
	cfg, err := config.Load("../../configs/config.toml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server.Mode = "test"
	cfg.RequestLog.RecordResponseBody = true
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard, TranslateError: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if err = model.Migrate(db); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	store := repository.Store{DB: db}
	f := &fixture{
		db:      db,
		cache:   &cache{data: map[string]string{}},
		mail:    &mail{},
		content: &service.Content{Root: root, Zone: time.UTC, Store: store},
	}
	t.Cleanup(f.content.Wait)
	f.router, err = router.New(cfg, handler.API{
		Auth:    service.Auth{Config: cfg.Auth, Store: store, Cache: f.cache, Mail: f.mail},
		Content: f.content,
	}, f)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) request(method, path, body, token string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func (f *fixture) call(t *testing.T, method, path, body, token string, status int) map[string]any {
	t.Helper()
	w := f.request(method, path, body, token)
	var response struct {
		Code      int
		Data      map[string]any
		RequestID string `json:"request_id"`
	}
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &response) != nil ||
		response.RequestID == "" || response.RequestID != w.Header().Get("X-Request-Id") ||
		status == 200 && response.Code != 0 ||
		status != 200 && (response.Code/100 != status || response.Data != nil) {
		// 登录响应可能含完整令牌，天气查询串可能含地址，失败时只输出定位所需字段。
		route, _, _ := strings.Cut(path, "?")
		t.Fatalf("%s %s: expected HTTP %d, got %d (code %d)", method, route, status, w.Code, response.Code)
	}
	return response.Data
}

const address = `{"email":" User@Example.com "}`

func credentials(code string) string {
	return fmt.Sprintf(`{"email":"user@example.com","code":%q}`, code)
}

func (f *fixture) login(t *testing.T) string {
	t.Helper()
	f.call(t, "POST", "/auth/email-codes", address, "", 200)
	data := f.call(t, "POST", "/auth/login", credentials(f.mail.code), "", 200)
	return data["access_token"].(string)
}

func (f *fixture) image(t *testing.T) {
	t.Helper()
	if err := f.db.Create(&model.Image{
		BingDate:       "20261229",
		Title:          "雪山",
		ResolutionTag:  "UHD",
		DownloadStatus: 1,
		FileSize:       10,
		LocalPath:      "photo.jpg",
		SHA256:         "abcd",
		UHDURL:         "https://www.bing.com/photo_UHD.jpg",
		RawJSON:        "{}",
	}).Error; err != nil {
		t.Fatal(err)
	}
}
