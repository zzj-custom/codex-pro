package pkg

import (
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
)

// Reply 统一生成 JSON 契约。未知错误只记录类型，对客户端返回通用提示，防止内部异常泄露连接信息。
func Reply(c *gin.Context, data any, err error) {
	p := &Problem{0, "ok"}
	status := 200
	if err != nil {
		if !errors.As(err, &p) {
			Log(c.Request.Context()).Error("request failed", "error_type", fmt.Sprintf("%T", err))
			p = Internal
		}
		c.Set("error", p.Message)
		c.Abort()
		data = nil
		status = p.Code / 100
	}
	c.JSON(status, gin.H{"code": p.Code, "message": p.Message, "data": data, "request_id": c.GetString("request_id")})
}
