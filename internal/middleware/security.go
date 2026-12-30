package middleware

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"codex-pro/internal/config"
	"codex-pro/internal/pkg"
	"codex-pro/internal/service"
)

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

// RequestID 只接受有限长度的安全字符。Gin、标准 Context 和响应头使用同一个标识，方便跨层关联。
func RequestID(c *gin.Context) {
	id := c.GetHeader("X-Request-Id")
	if !validID.MatchString(id) {
		id = pkg.ID()
	}
	c.Set("request_id", id)
	c.Header("X-Request-Id", id)
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), pkg.RequestID, id))
	c.Next()
}

// CORS 只对配置中允许的来源返回跨域响应头，Vary 防止缓存复用其他来源的响应。
func CORS(origins []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && (slices.Contains(origins, origin) || slices.Contains(origins, "*")) {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-Id, Range")
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			c.Header("Access-Control-Expose-Headers", "X-Request-Id, ETag, Content-Disposition, Content-Range")
			if c.Request.Method == "OPTIONS" {
				c.AbortWithStatus(204)
				return
			}
		}
		c.Next()
	}
}

// Limits 先拒绝已声明超长的请求，再通过 MaxBytesReader 限制分块传输或未声明长度的请求。
func Limits(cfg config.Server) gin.HandlerFunc {
	limit := rate.NewLimiter(rate.Limit(cfg.RequestsPerSecond), cfg.RequestsPerSecond)
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		if !limit.Allow() {
			pkg.Reply(c, nil, pkg.Limited)
			return
		}
		if c.Request.ContentLength > cfg.MaxRequestBodyBytes {
			pkg.Reply(c, nil, pkg.BadInput)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, cfg.MaxRequestBodyBytes)
		c.Next()
	}
}

type window struct {
	start time.Time
	count int
}

// Hourly 为不同路由分配独立的 IP 计数表。窗口从首次访问开始，定期回收过期地址。
// 该限制作用于单个进程，邮箱冷却和验证码试错次数由共享存储额外约束。
func Hourly(maximum int) gin.HandlerFunc {
	var mu sync.Mutex
	ips := map[string]window{}
	sweep := time.Now()
	return func(c *gin.Context) {
		now, ip := time.Now(), c.ClientIP()
		mu.Lock()
		if now.Sub(sweep) >= time.Minute {
			for key, w := range ips {
				if now.Sub(w.start) >= time.Hour {
					delete(ips, key)
				}
			}
			sweep = now
		}
		w := ips[ip]
		if now.Sub(w.start) >= time.Hour {
			w = window{start: now}
		}
		w.count++
		ips[ip] = w
		mu.Unlock()
		if w.count > maximum {
			pkg.Reply(c, nil, pkg.Limited)
			return
		}
		c.Next()
	}
}

// Auth 区分必选和可选身份。只有已验证的令牌才能写入 user_id；可选身份校验失败时按访客处理。
// 必须登录的路由保留底层数据库故障，避免把服务异常误报为凭证失效。
func Auth(auth service.Auth, required bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := strings.Fields(c.GetHeader("Authorization"))
		if len(header) == 2 && strings.EqualFold(header[0], "Bearer") {
			claims, err := auth.Authenticate(c.Request.Context(), header[1])
			if err == nil {
				c.Set("user_id", claims.UID)
				c.Set("claims", claims)
				c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), pkg.UserID, claims.UID))
				c.Next()
				return
			}
			if required && !errors.Is(err, pkg.Unauthorized) {
				pkg.Reply(c, nil, err)
				return
			}
		}
		if required {
			pkg.Reply(c, nil, pkg.Unauthorized)
			return
		}
		c.Next()
	}
}
