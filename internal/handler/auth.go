package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/application"
	"pft.local/codex-pro/internal/domain"
	m "pft.local/codex-pro/internal/middleware"
)

// decode 仅接收单个结构明确的 JSON 对象，拒绝未知字段和尾随数据。
func decode(c *gin.Context, obj any) bool {
	d := json.NewDecoder(c.Request.Body)
	d.DisallowUnknownFields()
	err := d.Decode(obj)
	if err == nil {
		err = d.Decode(new(any))
		if err == io.EOF {
			return true
		}
		m.Fail(c, 40000, "请求体只能包含一个 JSON 对象，请移除尾随数据")
		return false
	}
	var large *http.MaxBytesError
	var field *json.UnmarshalTypeError
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &large):
		m.Fail(c, 40000, "请求体超过 2 MiB 限制")
	case errors.As(err, &syntax):
		m.Fail(c, 40000, fmt.Sprintf("JSON 语法错误，请检查第 %d 字节附近的格式", syntax.Offset))
	case errors.Is(err, io.ErrUnexpectedEOF):
		m.Fail(c, 40000, "JSON 对象不完整，请检查引号和括号")
	case strings.HasPrefix(err.Error(), "json: unknown field"):
		allowed := "email"
		if _, login := obj.(*api.LoginRequest); login {
			allowed = "email、code"
		}
		m.Fail(c, 40000, "JSON 包含不支持的字段，仅允许 "+allowed)
	case err == io.EOF:
		m.Fail(c, 40000, "请求体不能为空，请提交 JSON 对象")
	case errors.As(err, &field) && (field.Field == "email" || field.Field == "code"):
		m.Fail(c, 40000, field.Field+" 必须是 JSON 字符串")
	default:
		m.Fail(c, 40000, "请求体解析失败，请检查 JSON 语法、字段名和类型")
	}
	return false
}

// Send 校验邮箱并申请验证码，响应仅含有效期和重发等待时间。
func (h Handler) Send(c *gin.Context) {
	var q api.SendEmailCodeRequest
	if !decode(c, &q) {
		return
	}
	if domain.Email(q.Email) == "" {
		m.Fail(c, 40000, "email 必填，请使用不带显示名的有效邮箱，最长 128 字节")
		return
	}
	call(c, h.Client.SendEmailCode, &q, false)
}

// Login 检查六位字符串以保留前导零，交由身份服务完成登录。
func (h Handler) Login(c *gin.Context) {
	var q api.LoginRequest
	if !decode(c, &q) {
		return
	}
	if domain.Email(q.Email) == "" {
		m.Fail(c, 40000, "email 必填，请使用不带显示名的有效邮箱，最长 128 字节")
		return
	}
	if !domain.Code.MatchString(q.Code) {
		m.Fail(c, 40000, "code 必须是六位数字字符串，请保留前导零")
		return
	}
	call(c, h.Client.Login, &q, false)
}

// Logout 转交当前授权头申请撤销会话，重复退出由身份服务裁决。
func (h Handler) Logout(c *gin.Context) { call(c, h.Client.Logout, &application.Empty{}, true) }
