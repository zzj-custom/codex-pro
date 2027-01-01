package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

var messages = map[int]string{
	0:     "ok",
	40000: "参数错误",
	40001: "验证码错误或已过期",
	40100: "登录已失效",
	40300: "无权访问",
	40400: "资源不存在",
	42600: "请使用 WebSocket 升级请求",
	42900: "操作过于频繁",
	50000: "内部错误",
	50200: "上游服务异常",
	50300: "服务暂不可用",
}

// Response 定义 HTTP 与 WebSocket 业务帧共用的响应外壳。
type Response struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	ID      string `json:"request_id"`
	Data    any    `json:"data"`
}

// Body 为普通 JSON 和天气帧构造相同的业务响应结构。
func Body(id string, code int, data any) Response { return Response{code, messages[code], id, data} }

// operation 只使用框架的路由模板，不回显用户提供的路径或参数。
func operation(c *gin.Context) string {
	switch c.FullPath() {
	case "/api/v1/auth/email-codes":
		return "申请邮箱验证码"
	case "/api/v1/auth/login":
		return "登录"
	case "/api/v1/auth/logout":
		return "退出登录"
	case "/api/v1/images":
		return "查询图片列表"
	case "/api/v1/images/:id":
		return "查询图片详情"
	case "/api/v1/images/:id/like":
		if c.Request.Method == http.MethodDelete {
			return "取消点赞"
		}
		return "点赞"
	case "/api/v1/images/:id/download":
		return "下载图片"
	case "/api/v1/daily-quotes":
		return "查询每日一言"
	case "/api/v1/weather/ws":
		return "订阅天气"
	case "/api/v1/news":
		return "查询新闻摘要"
	case "/api/v1/news/details":
		return "查询新闻详情列表"
	case "/api/v1/news/:id":
		return "查询单篇新闻"
	default:
		return "请求处理"
	}
}

// Fail 仅接收本地定义的安全提示，绝不透传依赖错误或未知参数名。
func Fail(c *gin.Context, code int, detail string) {
	out := Body(c.GetString("id"), code, nil)
	if detail != "" {
		out.Message = detail
	}
	if code == 40100 && c.GetHeader("Authorization") == "" {
		out.Message = "缺少登录凭据，请使用 Bearer 令牌"
	}
	out.Message = operation(c) + "失败，" + out.Message
	c.Set("error_code", code)
	c.Set("error_message", out.Message)
	c.AbortWithStatusJSON(code/100, out)
}
