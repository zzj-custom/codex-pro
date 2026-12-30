package middleware

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

type Sink interface{ Push(model.RequestLog) }

// capture 只截取响应前缀用于日志，完整内容始终写给客户端。下载路由不会安装此包装器。
type capture struct {
	gin.ResponseWriter
	body  []byte
	limit int
}

func (w *capture) Write(b []byte) (int, error) {
	if n := w.limit - len(w.body); n > 0 {
		w.body = append(w.body, b[:min(n, len(b))]...)
	}
	return w.ResponseWriter.Write(b)
}

func (w *capture) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func clip(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}

func secret(key string) bool {
	key = strings.ToLower(key)
	switch key {
	case "address", "key", "amap_key", "email", "nickname", "authorization":
		return true
	}
	return strings.Contains(key, "token") || strings.Contains(key, "password") ||
		strings.Contains(key, "secret") || strings.Contains(key, "code")
}

func redact(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			if secret(k) {
				x[k] = "***"
			} else {
				redact(v)
			}
		}
	case []any:
		for _, v := range x {
			redact(v)
		}
	}
}

// summary 对完整 JSON 递归脱敏后再按字节截断。对于已经截断或非法的 JSON，
// 无法确认敏感字段边界，故只保留固定提示，不回退到原始字符串。
func summary(raw []byte, limit int) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "[invalid or truncated JSON]"
	}
	redact(v)
	b, _ := json.Marshal(v)
	return clip(string(b), limit)
}

func query(q url.Values) string {
	for k := range q {
		if secret(k) {
			q.Set(k, "***")
		}
	}
	return clip(q.Encode(), 1024)
}

// 请求开始和结束共用脱敏后的记录。提前限流或异常时，Recovery 也能独立生成记录。
func request(c *gin.Context) *model.RequestLog {
	if rec, ok := c.Get("request_log"); ok {
		return rec.(*model.RequestLog)
	}
	r := c.Request
	rec := &model.RequestLog{
		RequestID:    c.GetString("request_id"),
		Method:       clip(r.Method, 16),
		Path:         clip(r.URL.Path, 512),
		RoutePattern: c.FullPath(),
		ClientIP:     c.ClientIP(),
		UserAgent:    clip(r.UserAgent(), 512),
	}
	// 无效的天气查询也可能包含用户地址，整段省略，避免拼错参数名时泄露。
	if r.URL.RawQuery != "" && rec.RoutePattern != "/api/v1/weather/ws" {
		rec.RawQuery = query(r.URL.Query())
	}
	if raw := r.Referer(); raw != "" {
		if ref, err := url.Parse(raw); err == nil {
			rec.Referer = clip(ref.Host+ref.Path, 1024)
		}
	}
	c.Set("request_log", rec)
	return rec
}

// RequestLog 在请求大小受限后读取 JSON，并恢复 Body 供后续 Handler 再次读取。
// 表单和其他非 JSON 正文只记录类型和大小，避免收集文件或未脱敏的表单字段。
func RequestLog(cfg config.RequestLog) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		req := request(c)
		if r.Body != nil && r.ContentLength != 0 {
			if c.ContentType() == "application/json" {
				b, err := io.ReadAll(r.Body)
				if err != nil {
					pkg.Reply(c, nil, pkg.BadInput)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(b))
				req.RequestBody = summary(b, cfg.MaxBodyLength)
			} else {
				req.RequestBody = fmt.Sprintf("%.128s (%d bytes)", c.ContentType(), r.ContentLength)
			}
		}
		if cfg.Enabled && cfg.RecordResponseBody && !strings.HasSuffix(req.RoutePattern, "/download") &&
			req.RoutePattern != "/api/v1/weather/ws" {
			c.Writer = &capture{ResponseWriter: c.Writer, limit: cfg.MaxBodyLength}
		}
		pkg.Log(r.Context()).Info("request started",
			"method", req.Method, "path", req.Path, "query", req.RawQuery,
			"ip", req.ClientIP, "ua", req.UserAgent, "body", req.RequestBody)
		c.Next()
	}
}

// Recovery 在最外层统一收尾，确保限流、认证失败和 panic 都会记录最终状态码与耗时。
func Recovery(cfg config.Config, sink Sink) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		defer func() {
			failure := recover()
			log := pkg.Log(c.Request.Context())
			rec := request(c)
			rec.CreatedAt = start
			if failure != nil {
				log.Error("panic", "type", fmt.Sprintf("%T", failure), "stack", string(debug.Stack()),
					"path", rec.Path, "query", rec.RawQuery, "body", rec.RequestBody)
				// 流式下载已写出响应头时不能再追加 JSON，否则会污染二进制文件。此时仅在日志中标记异常。
				if !c.Writer.Written() {
					pkg.Reply(c, nil, pkg.Internal)
				}
				c.Set("error", "panic")
			}
			elapsed := time.Since(start)
			rec.StatusCode = c.Writer.Status()
			rec.LatencyMS = elapsed.Milliseconds()
			rec.ResponseSize = max(0, c.Writer.Size())
			rec.ErrorMsg = c.GetString("error")
			rec.UserID = c.GetUint64("user_id")
			if w, ok := c.Writer.(*capture); ok && utf8.Valid(w.body) {
				rec.ResponseBody = summary(w.body, cfg.RequestLog.MaxBodyLength)
			}
			level := slog.LevelInfo
			if elapsed >= cfg.Log.SlowRequestThreshold || rec.StatusCode >= 500 {
				level = slog.LevelWarn
			}
			log.Log(c.Request.Context(), level, "request finished",
				"path", rec.Path, "status", rec.StatusCode, "latency_ms", rec.LatencyMS,
				"response_size", rec.ResponseSize, "uid", rec.UserID, "error", rec.ErrorMsg)
			if cfg.RequestLog.Enabled && sink != nil {
				sink.Push(*rec)
			}
		}()
		c.Next()
	}
}
