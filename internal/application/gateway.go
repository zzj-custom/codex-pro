// Package application 定义数据服务端口，编排流式交付、观察重连和异步审计。
package application

import (
	"context"

	"google.golang.org/protobuf/types/known/emptypb"

	"pft.local/codex-pro/api"
)

// Empty 表示无业务字段的请求或响应。
type Empty = emptypb.Empty

// Caller 携带网关确认的请求信息和可选身份，不允许客户端指定用户编号。
type Caller struct {
	ID, IP, Token string
	RequireLogin  bool
}

// Result 记录单次调用的响应、业务码及服务端确认的用户编号。
type Result[T any] struct {
	Value   T
	Code    int
	Message string
	UserID  uint64
}

// Endpoint 异步提交一次请求。每个调用独占一个结果通道，只交付一次最终结果。
type Endpoint[I, O any] func(context.Context, Caller, I) <-chan Result[O]

// Stream 只暴露应用读取下一帧所需的最小能力。
type Stream[T any] interface {
	// Recv 读取一帧，正常结束返回 io.EOF，其他错误必须交给调用方处理。
	Recv() (T, error)
}

// Gateway 集中声明前端所需的调用端口，通信实现由启动入口注入。
type Gateway struct {
	SendEmailCode     Endpoint[*api.SendEmailCodeRequest, *api.CodeReceipt]
	Login             Endpoint[*api.LoginRequest, *api.LoginResult]
	Logout            Endpoint[*Empty, *Empty]
	ListImages        Endpoint[*api.ListImagesRequest, *api.ImagePage]
	GetImage          Endpoint[*api.ImageId, *api.Image]
	SetImageLike      Endpoint[*api.LikeRequest, *api.LikeResult]
	RecordDownload    Endpoint[*api.ImageId, *Empty]
	GetDailyQuote     Endpoint[*api.QuoteRequest, *api.DailyQuote]
	SelectWeather     Endpoint[*api.SelectWeatherRequest, *api.Weather]
	GetWeatherStatus  Endpoint[*Empty, *api.WeatherStatus]
	ListNews          Endpoint[*api.NewsListRequest, *api.NewsPage]
	ListNewsDetails   Endpoint[*api.NewsListRequest, *api.NewsDetailsPage]
	GetNews           Endpoint[*api.NewsId, *api.NewsDetail]
	AppendRequestLogs Endpoint[*api.LogBatch, *api.LogReceipt]

	Download  func(context.Context, Caller, *api.DownloadRequest) (Stream[*api.DownloadPart], error)
	Watch     func(context.Context, Caller) (Stream[*api.Weather], error)
	ErrorCode func(error) int
}
