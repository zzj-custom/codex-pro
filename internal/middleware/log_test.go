package middleware

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
)

// 用同步接收器检查异常返回时最终入队的记录，避免依赖后台协程的刷新时间。
type recorder struct{ rows []model.RequestLog }

func (r *recorder) Push(row model.RequestLog) { r.rows = append(r.rows, row) }

func TestRecoveryAndRedaction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	sink := new(recorder)
	cfg := config.Config{RequestLog: config.RequestLog{Enabled: true, RecordResponseBody: true, MaxBodyLength: 512}}
	engine.Use(Recovery(cfg, sink), RequestID, RequestLog(cfg.RequestLog))
	engine.NoRoute(func(c *gin.Context) { panic("untrusted input") })
	w := httptest.NewRecorder()
	body := `{"items":[{"password":"private","Secret":"private","email":"private","Code":"private"}]}`
	req := httptest.NewRequest("POST", "/missing?token=private", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-Id", "known-id")
	engine.ServeHTTP(w, req)
	if w.Code != 500 || w.Header().Get("X-Request-Id") != "known-id" || len(sink.rows) != 1 {
		t.Fatal(w)
	}
	row := sink.rows[0]
	if row.StatusCode != 500 || row.ErrorMsg != "panic" ||
		row.RequestID != "known-id" || !strings.Contains(row.RequestBody, "***") {
		t.Fatal(row)
	}
	if strings.Contains(row.RequestBody+row.RawQuery+row.ResponseBody, "private") ||
		strings.Contains(w.Body.String(), "untrusted input") {
		t.Fatal("sensitive info exposed")
	}
}

func TestInvalidJSONIsNotLogged(t *testing.T) {
	if strings.Contains(summary([]byte(`{"password":"private`), 128), "private") {
		t.Fatal("incomplete credential leaked")
	}
}
