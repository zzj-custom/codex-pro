// Package router 统一注册前端入口，管理可信代理及关停期间的请求计数。
package router

import (
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/internal/handler"
	m "pft.local/codex-pro/internal/middleware"
)

// HealthPath 仅供本机容器探针使用。
const HealthPath = "/healthz"

// Router 跟踪普通请求和升级连接，确保关停后不会继续接受工作。
type Router struct {
	engine  *gin.Engine
	mu      sync.Mutex
	closing bool
	active  sync.WaitGroup
}

// New 建立可信代理与中间件链，集中注册全部十三个公开入口。
func New(h handler.Handler) (*Router, error) {
	gin.SetMode(gin.ReleaseMode)
	g := gin.New()
	g.RedirectTrailingSlash = false
	if err := g.SetTrustedProxies(h.Config.Server.Proxies); err != nil {
		return nil, err
	}
	// 在业务中间件之前注册，避免探针消耗限流额度或产生访问日志。
	g.GET(HealthPath, m.Recover, h.Health)
	g.Use(m.Trace(h.Queue), m.Recover, m.Origin(h.Config.Server.Origins), m.Limits(h.Config.Server.Rate), m.BodyLimit)
	g.NoRoute(func(c *gin.Context) { m.Fail(c, 40400, "未匹配到接口，请检查请求路径和 HTTP 方法") })
	v := g.Group("/api/v1")
	v.POST("/auth/email-codes", h.Send)
	v.POST("/auth/login", h.Login)
	v.POST("/auth/logout", h.Logout)
	v.GET("/images", h.Images)
	v.GET("/images/:id", h.Image)
	v.GET("/images/:id/download", h.Download)
	v.PUT("/images/:id/like", h.Like)
	v.DELETE("/images/:id/like", h.Like)
	v.GET("/daily-quotes", h.Quote)
	v.GET("/weather/ws", h.Weather)
	v.GET("/news", h.News)
	v.GET("/news/details", h.News)
	v.GET("/news/:id", h.NewsById)
	return &Router{engine: g}, nil
}

// ServeHTTP 在同一把锁下检查关闭状态并登记请求，防止排空期间新增工作。
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		w.WriteHeader(503)
		return
	}
	r.active.Add(1)
	r.mu.Unlock()
	defer r.active.Done()
	r.engine.ServeHTTP(w, req)
}

// Wait 拒绝新请求并等待所有已登记处理器，包括 HTTP 升级后的长连接。
// http.Server.Shutdown 不等待升级后的 WebSocket，独立等待防止提前关闭日志队列。
func (r *Router) Wait() {
	r.mu.Lock()
	r.closing = true
	r.mu.Unlock()
	r.active.Wait()
}
