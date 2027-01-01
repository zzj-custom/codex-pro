// Package rpc 将应用端口绑定到复用的 gRPC 客户端，负责元数据、截止时间和安全错误映射。
package rpc

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/application"
	"pft.local/codex-pro/internal/config"
	"pft.local/codex-pro/internal/platform"
)

// New 将复用连接上的各服务方法绑定到应用端口，按用例分配超时。
func New(c grpc.ClientConnInterface, cfg config.GRPC) *application.Gateway {
	image := api.NewImageServiceClient(c)
	auth := api.NewAuthServiceClient(c)
	weather := api.NewWeatherServiceClient(c)
	news := api.NewNewsServiceClient(c)
	quote := api.NewQuoteServiceClient(c)
	log := api.NewLogServiceClient(c)

	// 业务请求限制在途数量。计数和日志由独立消费者控制并发，保留各自的发送能力。
	requests := make(chan struct{}, cfg.MaxInFlight)
	background := make(chan struct{}, 4)
	return &application.Gateway{
		SendEmailCode:     bind("SendEmailCode", requests, auth.SendEmailCode, cfg.EmailTimeout),
		Login:             bind("Login", requests, auth.Login, cfg.RequestTimeout),
		Logout:            bind("Logout", requests, auth.Logout, cfg.RequestTimeout),
		ListImages:        bind("ListImages", requests, image.ListImages, cfg.RequestTimeout),
		GetImage:          bind("GetImage", requests, image.GetImage, cfg.RequestTimeout),
		SetImageLike:      bind("SetImageLike", requests, image.SetImageLike, cfg.RequestTimeout),
		RecordDownload:    bind("RecordDownload", background, image.RecordDownload, cfg.RequestTimeout),
		GetDailyQuote:     bind("GetDailyQuote", requests, quote.GetDailyQuote, cfg.RequestTimeout),
		SelectWeather:     bind("SelectWeather", requests, weather.SelectWeather, cfg.WeatherSelectTimeout),
		GetWeatherStatus:  bind("GetWeatherStatus", requests, weather.GetWeatherStatus, cfg.WeatherStatusTimeout),
		ListNews:          bind("ListNews", requests, news.ListNews, cfg.RequestTimeout),
		ListNewsDetails:   bind("ListNewsDetails", requests, news.ListNewsDetails, cfg.RequestTimeout),
		GetNews:           bind("GetNews", requests, news.GetNews, cfg.RequestTimeout),
		AppendRequestLogs: bind("AppendRequestLogs", background, log.AppendRequestLogs, cfg.LogTimeout),

		Download: func(ctx context.Context, who application.Caller, in *api.DownloadRequest) (application.Stream[*api.DownloadPart], error) {
			return image.DownloadImage(outgoing(ctx, who), in)
		},
		Watch: func(ctx context.Context, who application.Caller) (application.Stream[*api.Weather], error) {
			return weather.WatchWeather(outgoing(ctx, who), &application.Empty{})
		},
		ErrorCode: Business,
	}
}

// outgoing 按白名单写入请求编号、地址与必要身份，不信任前端传来的用户编号。
func outgoing(ctx context.Context, who application.Caller) context.Context {
	fields := []string{"x-request-id", who.ID}
	if who.IP != "" {
		fields = append(fields, "x-client-ip", who.IP)
	}
	if who.Token != "" {
		fields = append(fields, "authorization", who.Token)
	}
	if who.RequireLogin {
		fields = append(fields, "x-require-login", "true")
	}
	return metadata.AppendToOutgoingContext(ctx, fields...)
}

// bind 提交后立即交还结果通道。容量为一使取消后的迟到结果不会阻塞发送协程。
func bind[I, O any](name string, slots chan struct{}, method func(context.Context, I, ...grpc.CallOption) (O, error), timeout time.Duration) application.Endpoint[I, O] {
	return func(parent context.Context, who application.Caller, in I) <-chan application.Result[O] {
		done := make(chan application.Result[O], 1)
		select {
		case slots <- struct{}{}:
		default:
			slog.Warn("gRPC 并发名额已满", "request_id", who.ID, "rpc", name, "capacity", cap(slots))
			// 过载时拒绝新请求，禁止无限排队或恢复后补发过期的写操作。
			done <- application.Result[O]{Code: 50300, Message: "网关并发已满，请求未提交到数据服务"}
			return done
		}
		ctx, end := context.WithTimeout(outgoing(parent, who), timeout)
		go func() {
			start := time.Now()
			var result application.Result[O]
			defer func() {
				// 异步执行位于 Gin 恢复中间件之外，异常也必须交还名额并唤醒调用方。
				if recover() != nil {
					slog.Error("gRPC 客户端调用异常", "request_id", who.ID, "rpc", name, "stack", platform.Stack())
					result = application.Result[O]{Code: 50000, Message: "网关调用数据服务时发生异常"}
				}
				end()
				<-slots
				done <- result
			}()
			var md metadata.MD
			out, err := method(ctx, in, grpc.Header(&md))
			if err != nil {
				code, reason, msg := diagnose(err)
				if reason == "UPSTREAM_FAILED" {
					switch name {
					case "SendEmailCode":
						msg = "验证码邮件投递失败，请稍后重新申请"
					case "SelectWeather":
						msg = "地址解析或天气采集失败，请稍后重试"
					}
				}
				result.Code, result.Message = code, msg
				level := slog.LevelWarn
				if code >= 50000 && parent.Err() == nil {
					level = slog.LevelError
				}
				slog.Log(ctx, level, "gRPC 调用失败", "request_id", who.ID, "rpc", name, "code", code, "reason", reason, "grpc_status", status.Code(err).String(), "budget_ms", timeout.Milliseconds(), "elapsed_ms", time.Since(start).Milliseconds())
				return
			}
			result.Value = out
			if values := md.Get("x-user-id"); len(values) == 1 {
				result.UserID, _ = strconv.ParseUint(values[0], 10, 64)
			}
		}()
		return done
	}
}

// NewConn 只校验本地配置。首次业务调用才解析地址、建立连接，启动和换代都不等待对端。
func NewConn(t config.GRPC) (*grpc.ClientConn, error) {
	tls, err := t.Config()
	if err != nil {
		return nil, err
	}
	cds := insecure.NewCredentials()
	if tls != nil {
		cds = credentials.NewTLS(tls)
	}
	// 限制长时间离线后的重连间隔，只恢复传输连接，不重放已提交的业务命令。
	reconnect := backoff.DefaultConfig
	reconnect.MaxDelay = t.MaxReconnectDelay
	return grpc.NewClient(
		t.Address, grpc.WithTransportCredentials(cds),
		grpc.WithDisableRetry(),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: t.ConnectTimeout}),
	)
}
