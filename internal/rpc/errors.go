package rpc

import (
	"cmp"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Business 将受信错误域中的原因和 gRPC 状态转换成公开业务码，隐藏内部错误。
func Business(e error) int {
	code, _, _ := diagnose(e)
	return code
}

// 仅允许已知状态与原因的组合进入响应和日志，不能信任远端错误文本。
func diagnose(e error) (int, string, string) {
	st := status.Convert(e)
	reason := ""
	for _, d := range st.Details() {
		if v, ok := d.(*errdetails.ErrorInfo); ok && v.Domain == "codex.base.v1" {
			reason = v.Reason
		}
	}
	code := st.Code()
	n := cmp.Or(business[code][reason], defaults[code], 50000)
	if msg := tips[code][reason]; msg != "" {
		return n, reason, msg
	}
	return n, code.String(), cmp.Or(fallback[code], "数据服务调用异常，请提供 request_id 排查")
}

// 仅识别约定的状态和原因组合，身份错误缺少可信原因时按依赖故障处理。
var business = map[codes.Code]map[string]int{
	codes.InvalidArgument:  {"INVALID_CODE": 40001, "BAD_INPUT": 40000, "AMBIGUOUS_ADDRESS": 40000},
	codes.Unauthenticated:  {"INVALID_SESSION": 40100},
	codes.PermissionDenied: {"ACCOUNT_DISABLED": 40300},
	codes.Unavailable:      {"UPSTREAM_FAILED": 50200},
}

var defaults = map[codes.Code]int{
	codes.NotFound:          40400,
	codes.ResourceExhausted: 42900,
	codes.Unauthenticated:   50300,
	codes.PermissionDenied:  50300,
	codes.Unavailable:       50300,
	codes.DeadlineExceeded:  50300,
	codes.Canceled:          50300,
}

var tips = map[codes.Code]map[string]string{
	codes.InvalidArgument:   {"BAD_INPUT": "数据服务复核请求参数未通过", "INVALID_CODE": "验证码不正确、已使用或已过期，请核对最新邮件", "AMBIGUOUS_ADDRESS": "地址无法唯一匹配，请提供省市区或六位行政区编码"},
	codes.Unauthenticated:   {"INVALID_SESSION": "会话校验未通过，令牌无效、过期或已撤销，请重新登录"},
	codes.PermissionDenied:  {"ACCOUNT_DISABLED": "账号状态不允许登录"},
	codes.ResourceExhausted: {"CODE_LOCKED": "验证码已锁定，请等待冷却后重新申请", "RATE_LIMITED": "验证码重发间隔不足，请在上次申请 60 秒后重试"},
	codes.Unavailable:       {"UPSTREAM_FAILED": "外部服务调用未成功", "STORE_UNAVAILABLE": "数据服务读写失败，未确认操作结果", "WEATHER_UNAVAILABLE": "天气服务当前无法提供快照"},
}
var fallback = map[codes.Code]string{
	codes.NotFound:          "未找到符合条件的可用记录",
	codes.DeadlineExceeded:  "等待数据服务回执超时，未确认操作结果",
	codes.Canceled:          "等待数据服务回执时请求已取消",
	codes.Unavailable:       "数据服务连接不可用，未确认操作结果",
	codes.ResourceExhausted: "数据服务已达到请求或资源上限",
	codes.PermissionDenied:  "内部服务访问验证未通过",
	codes.Unauthenticated:   "内部服务身份验证未通过",
	codes.Internal:          "数据服务处理请求时发生内部异常",
}
