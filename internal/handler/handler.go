// Package handler 解析前端协议并输出 JSON、文件流或 WebSocket 帧，身份和数据交由内部服务裁决。
package handler

import (
	"context"
	"strings"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"

	"pft.local/codex-pro/internal/application"
	"pft.local/codex-pro/internal/config"
	m "pft.local/codex-pro/internal/middleware"
)

// Handler 为各入口提供请求上下文之外的共享依赖。
type Handler struct {
	Client   *application.Gateway
	Config   config.Config
	Queue    *application.Queue
	Shutdown context.Context
}

// caller 从已校验的请求标识和可信代理链构建调用身份，按需附加授权头。
func caller(c *gin.Context, auth bool) application.Caller {
	who := application.Caller{ID: c.GetString("id"), IP: c.ClientIP()}
	if auth {
		who.Token = bearer(c)
	}
	return who
}

// call 执行一次类型明确的调用，将业务错误和公开响应统一映射到 JSON。
func call[I any, O proto.Message](c *gin.Context, method application.Endpoint[I, O], req I, auth bool) {
	result := <-method(c.Request.Context(), caller(c, auth), req)
	if result.Code != 0 {
		if result.Code == 40400 {
			switch c.FullPath() {
			case "/api/v1/daily-quotes":
				result.Message = "该日期及允许的回退范围内没有每日一言"
			case "/api/v1/news/:id":
				result.Message = "该新闻不存在或已下架"
			case "/api/v1/images/:id", "/api/v1/images/:id/like":
				result.Message = "未找到对应 id 的图片"
			}
		}
		m.Fail(c, result.Code, result.Message)
		return
	}
	c.Set("uid", result.UserID)
	data, ok := view(result.Value)
	if !ok {
		m.Fail(c, 50200, "数据服务响应校验失败，缺少必填对象或时间字段无效")
		return
	}
	c.JSON(200, m.Body(c.GetString("id"), 0, data))
}

// bearer 过滤过长和不可打印的凭据，令牌语义与会话状态由数据服务核验。
func bearer(c *gin.Context) string {
	raw := c.GetHeader("Authorization")
	if len(raw) > 4096 || strings.IndexFunc(raw, func(r rune) bool { return r < 32 || r > 126 }) >= 0 {
		return ""
	}
	return raw
}
