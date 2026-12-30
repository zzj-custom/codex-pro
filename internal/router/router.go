package router

import (
	"log/slog"

	"github.com/gin-gonic/gin"

	"codex-pro/internal/config"
	"codex-pro/internal/handler"
	"codex-pro/internal/middleware"
	"codex-pro/internal/pkg"
)

// New 是业务路由的唯一注册入口。全局中间件按恢复、链路、跨域、安全、日志的顺序执行，
// 身份校验按具体接口挂载。公开下载可通过 TOML 切换为必须登录。
func New(cfg config.Config, api handler.API, sink middleware.Sink) (*gin.Engine, error) {
	gin.SetMode(cfg.Server.Mode)
	r := gin.New()
	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return nil, err
	}
	r.Use(
		middleware.Recovery(cfg, sink),
		middleware.RequestID,
		middleware.CORS(cfg.Server.AllowedOrigins),
		middleware.Limits(cfg.Server),
		middleware.RequestLog(cfg.RequestLog),
	)
	r.NoRoute(func(c *gin.Context) {
		pkg.Reply(c, nil, pkg.Missing)
	})
	required, optional := middleware.Auth(api.Auth, true), middleware.Auth(api.Auth, false)
	v1 := r.Group("/api/v1")
	auth := v1.Group("/auth")
	auth.POST("/email-codes", middleware.Hourly(cfg.Auth.SendPerHour), api.Send)
	auth.POST("/login", middleware.Hourly(cfg.Auth.LoginPerHour), api.Login)
	auth.POST("/logout", required, api.Logout)
	images := v1.Group("/images")
	images.GET("", optional, api.List)
	images.GET("/:id", optional, api.Detail)
	download := gin.HandlersChain{api.Download}
	if cfg.Server.DownloadRequiresLogin {
		download = gin.HandlersChain{required, api.Download}
	}
	images.GET("/:id/download", download...)
	images.PUT("/:id/like", required, api.SetLike)
	images.DELETE("/:id/like", required, api.SetLike)
	v1.GET("/daily-quotes", api.Quote)
	v1.GET("/weather/ws", middleware.Hourly(max(1, cfg.Weather.RequestsPerHour)), api.Weather.Serve)
	for _, route := range r.Routes() {
		slog.Info("route", "method", route.Method, "path", route.Path)
	}
	return r, nil
}
