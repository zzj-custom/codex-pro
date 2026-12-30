package pkg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"
)

// Problem 只携带可公开的业务码和提示。业务码的前三位是 HTTP 状态码。
type Problem struct {
	Code    int
	Message string
}

func (p *Problem) Error() string { return p.Message }

var (
	BadInput           = &Problem{40000, "请求参数错误"}
	InvalidCode        = &Problem{40001, "验证码错误或已过期"}
	Unauthorized       = &Problem{40100, "请登录或重新登录"}
	Forbidden          = &Problem{40300, "无权访问"}
	Missing            = &Problem{40400, "资源不存在"}
	Conflict           = &Problem{40900, "资源状态冲突"}
	Limited            = &Problem{42900, "请求过于频繁，请稍后重试"}
	TooMany            = &Problem{42900, "验证码错误次数过多已失效"}
	Internal           = &Problem{50000, "服务器内部错误"}
	WeatherUnavailable = &Problem{50300, "天气服务暂不可用"}
	Upstream           = &Problem{50200, "上游服务异常"}
)

type contextKey int

const (
	RequestID contextKey = iota
	UserID
)

// Log 从标准 Context 提取链路标识和已验证的用户 ID，业务层无需依赖 Gin 上下文。
func Log(ctx context.Context) *slog.Logger {
	l := slog.Default()
	if id := ctx.Value(RequestID); id != nil {
		l = l.With("request_id", id)
	}
	if uid := ctx.Value(UserID); uid != nil {
		l = l.With("user_id", uid)
	}
	return l
}

func ID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func Date(raw string) (string, error) {
	for _, format := range []string{"20060102", time.DateOnly} {
		if t, err := time.Parse(format, raw); err == nil {
			return t.Format("20060102"), nil
		}
	}
	return "", BadInput
}

var Permanent = errors.New("non-retryable upstream error")

// Retry 最多执行首次调用和 count 次重试。退避期间也监听取消信号，确保关机时无需等待下一次尝试。
func Retry(ctx context.Context, count int, delay time.Duration, fn func() error) error {
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := fn()
		if err == nil || i >= count || errors.Is(err, Permanent) {
			return err
		}
		Log(ctx).Warn("retry upstream", "attempt", i+1, "delay", delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
}
