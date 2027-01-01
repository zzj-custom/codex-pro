// Package middleware 统一处理来源、流量、请求标识、错误响应与脱敏审计。
package middleware

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/types/known/timestamppb"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/application"
	"pft.local/codex-pro/internal/domain"
	"pft.local/codex-pro/internal/platform"
)

// Trace 校验或生成请求编号，确保正常和异常出口都能形成审计摘要。
func Trace(q *application.Queue) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		id := c.GetHeader("X-Request-Id")
		if !platform.RequestID.MatchString(id) {
			id = platform.ID()
		}
		c.Set("id", id)
		c.Header("X-Request-Id", id)

		defer record(c, start, q)
		c.Next()
	}
}

// Recover 在响应提交前返回统一错误，已开始的文件流只能中断。
func Recover(c *gin.Context) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		if v != http.ErrAbortHandler {
			slog.Error("HTTP 处理异常", "route", c.FullPath(), "request_id", c.GetString("id"), "stack", platform.Stack())
		}
		if c.Writer.Written() {
			panic(http.ErrAbortHandler)
		}
		Fail(c, 50000, "网关处理时发生异常，请提供 request_id 排查")
	}()
	c.Next()
}

// record 提取路由、耗时和状态等允许记录的字段，跳过查询串和消息正文。
func record(c *gin.Context, start time.Time, q *application.Queue) {
	route, id := c.FullPath(), c.GetString("id")
	elapsed := time.Since(start)
	status := c.Writer.Status()
	if c.GetBool("upgraded") {
		status = 101
	}
	level := slog.LevelInfo
	switch {
	case status >= 500:
		level = slog.LevelError
	case status >= 400 || elapsed >= 500*time.Millisecond && status != 101:
		level = slog.LevelWarn
	}
	method := c.Request.Method
	if route == "" {
		method = "unmatched"
	}
	slog.Log(c.Request.Context(), level, "HTTP 请求结束", "request_id", id, "route", route, "method", method, "status", status, "code", c.GetInt("error_code"), "reason", c.GetString("error_message"), "elapsed_ms", elapsed.Milliseconds(), "bytes", max(0, c.Writer.Size()))
	if q != nil {
		// 只允许已匹配路由及数字 ID 入队，不读取头凭据、查询串、请求体或响应流。
		path := route
		if n := c.Param("id"); len(n) <= 20 && domain.Digits.MatchString(n) {
			path = strings.Replace(route, ":id", n, 1)
		}

		q.Log(&api.RequestLog{
			RequestId:    id,
			Method:       c.Request.Method,
			Path:         path,
			RoutePattern: route,
			ClientIp:     c.ClientIP(),
			StatusCode:   uint32(status),
			UserId:       c.GetUint64("uid"),
			LatencyMs:    time.Since(start).Milliseconds(),
			ResponseSize: int64(max(0, c.Writer.Size())),
			CreatedAt:    timestamppb.New(start),
		})
	}
}

// Origin 为普通请求和 WebSocket 统一检查来源，先处理预检再进入业务。
func Origin(origins []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Cache-Control", "private, no-store")
		c.Header("Vary", "Origin")
		if o := c.GetHeader("Origin"); o != "" {
			if !slices.Contains(origins, o) {
				Fail(c, 40300, "Origin 不在允许的来源列表")
				return
			}
			c.Header("Access-Control-Allow-Origin", o)
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-Id, Range, If-Range, If-Match, If-None-Match, If-Modified-Since, If-Unmodified-Since")
			c.Header("Access-Control-Expose-Headers", "X-Request-Id, ETag, Last-Modified, Content-Range, Content-Disposition, Accept-Ranges")
		}
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
	}
}

// BodyLimit 同时限制已知长度与分块请求，避免通过缺失长度头绕过读取限制。
func BodyLimit(c *gin.Context) {
	if c.Request.ContentLength > 2<<20 {
		Fail(c, 40000, "请求体超过 2 MiB 限制")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
}
