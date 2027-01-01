package handler

import (
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/platform"
)

// view 只输出已声明的前端字段。协议新增的内部信息不会自动出现在 JSON 中。
func view(message proto.Message) (any, bool) {
	if message == nil || !message.ProtoReflect().IsValid() {
		return nil, false
	}
	switch v := message.(type) {
	case *api.ImagePage:
		return page(v.Items, v.Page, v.PageSize, v.Total, imageView)
	case *api.Image:
		return imageView(v)
	case *api.NewsPage:
		return page(v.Items, v.Page, v.PageSize, v.Total, summaryView)
	case *api.NewsDetailsPage:
		return page(v.Items, v.Page, v.PageSize, v.Total, articleView)
	case *api.NewsDetail:
		return articleView(v)
	case *api.Weather:
		return weatherView(v)
	case *api.CodeReceipt:
		return map[string]any{"expires_in": v.ExpiresIn, "resend_after": v.ResendAfter}, true
	case *api.LoginResult:
		return loginView(v)
	case *api.LikeResult:
		return map[string]any{"image_id": v.ImageId, "like_count": v.LikeCount, "is_liked": v.IsLiked}, true
	case *api.DailyQuote:
		return map[string]any{
			"date": v.Date, "content": v.Content, "note": v.Note, "translation": v.Translation,
			"author": v.Author, "caption": v.Caption, "picture": v.Picture, "picture2": v.Picture2,
			"tts": v.Tts, "is_fallback": v.IsFallback,
		}, true
	case *emptypb.Empty:
		return struct{}{}, true
	}
	return nil, false
}

// loginView 限定可返回的账户资料，拒绝缺失用户的登录结果。
func loginView(v *api.LoginResult) (any, bool) {
	u := v.User
	if u == nil {
		return nil, false
	}
	return map[string]any{
		"access_token": v.AccessToken, "token_type": v.TokenType, "expires_in": v.ExpiresIn, "is_new_user": v.IsNewUser,
		"user": map[string]any{"id": u.Id, "email": u.Email, "nickname": u.Nickname, "avatar": u.Avatar},
	}, true
}

// page 一次分配整页结果，保留空数组和总数，任何一条损坏都不发送部分成功响应。
func page[I, O any](rows []I, number, size uint32, total uint64, convert func(I) (O, bool)) (any, bool) {
	items := make([]O, len(rows))
	for i, row := range rows {
		item, ok := convert(row)
		if !ok {
			return nil, false
		}
		items[i] = item
	}
	return map[string]any{"items": items, "page": number, "page_size": size, "total": total}, true
}

// localTime 将已校验的时间戳转换为前端约定的北京时间。
func localTime(t *timestamppb.Timestamp) string {
	return t.AsTime().In(platform.Zone).Format(time.RFC3339Nano)
}

// imageItem 保留数值 ID、零计数和未点赞状态，不公开文件路径。
type imageItem struct {
	ID            uint64 `json:"id"`
	Created       string `json:"created_at"`
	Date          string `json:"date"`
	Title         string `json:"title"`
	Copyright     string `json:"copyright"`
	CopyrightLink string `json:"copyright_link"`
	UHD           string `json:"uhd_url"`
	Size          int64  `json:"file_size"`
	Width         uint32 `json:"width"`
	Height        uint32 `json:"height"`
	Resolution    string `json:"resolution_tag"`
	Status        uint32 `json:"download_status"`
	Likes         uint64 `json:"like_count"`
	Downloads     uint64 `json:"download_count"`
	Liked         bool   `json:"is_liked"`
	DownloadURL   string `json:"download_url"`
}

// imageView 让列表与详情共用图片描述，下载链接始终指向本站。
func imageView(v *api.Image) (imageItem, bool) {
	if v == nil || !v.CreatedAt.IsValid() {
		return imageItem{}, false
	}
	return imageItem{
		ID: v.Id, Created: localTime(v.CreatedAt), Date: v.Date, Title: v.Title,
		Copyright: v.Copyright, CopyrightLink: v.CopyrightLink, UHD: v.UhdUrl,
		Size: v.FileSize, Width: v.Width, Height: v.Height, Resolution: v.ResolutionTag,
		Status: v.DownloadStatus, Likes: v.LikeCount, Downloads: v.DownloadCount, Liked: v.IsLiked,
		DownloadURL: "/api/v1/images/" + strconv.FormatUint(v.Id, 10) + "/download",
	}, true
}

// newsItem 只包含授权摘要，省略详情专属的正文和采集时间。
type newsItem struct {
	ID        uint64 `json:"id"`
	Source    string `json:"source"`
	SourceID  string `json:"source_item_id"`
	Title     string `json:"title"`
	Publisher string `json:"publisher"`
	Summary   string `json:"summary"`
	Cover     string `json:"cover_url"`
	URL       string `json:"source_url"`
	Published string `json:"published_at"`
	Channel   string `json:"channel"`
	Category  string `json:"category"`
	Author    string `json:"author"`
}

// summaryView 核验发布时间，明确区分本地数字编号和上游字符串键。
func summaryView(v *api.NewsSummary) (newsItem, bool) {
	if v == nil || !v.PublishedAt.IsValid() {
		return newsItem{}, false
	}
	return newsItem{
		ID: v.Id, Source: v.Source, SourceID: v.SourceItemId, Title: v.Title, Publisher: v.Publisher,
		Summary: v.Summary, Cover: v.CoverUrl, URL: v.SourceUrl, Published: localTime(v.PublishedAt),
		Channel: v.Channel, Category: v.Category, Author: v.Author,
	}, true
}

// articleItem 将摘要平铺到详情层，空正文仍保留对应字段。
type articleItem struct {
	newsItem
	Content string `json:"content"`
	Crawled string `json:"crawled_at"`
}

// articleView 同时要求摘要和采集时间有效，供单篇和分页详情使用。
func articleView(v *api.NewsDetail) (articleItem, bool) {
	if v == nil || !v.CrawledAt.IsValid() {
		return articleItem{}, false
	}
	item, ok := summaryView(v.Article)
	return articleItem{item, v.Content, localTime(v.CrawledAt)}, ok
}

// forecast 保留预报零值，避免为每天的五个字段构建哈希表。
type forecast struct {
	Date  string  `json:"date"`
	Day   string  `json:"day_weather"`
	Night string  `json:"night_weather"`
	Max   float64 `json:"temp_max"`
	Min   float64 `json:"temp_min"`
}

// weatherView 保留可空湿度、完整预报和三个独立时间字段。
func weatherView(v *api.Weather) (any, bool) {
	if !v.ReportTime.IsValid() || !v.ForecastTime.IsValid() || !v.CrawledAt.IsValid() {
		return nil, false
	}
	days := make([]forecast, len(v.Daily))
	for i, d := range v.Daily {
		if d == nil {
			return nil, false
		}
		days[i] = forecast{d.Date, d.DayWeather, d.NightWeather, d.TempMax, d.TempMin}
	}
	return map[string]any{
		"region": v.Region, "province": v.Province, "adcode": v.Adcode, "temperature": v.Temperature,
		"condition": v.Condition, "temp_max": v.TempMax, "temp_min": v.TempMin, "humidity": v.Humidity,
		"wind_direction": v.WindDirection, "wind_power": v.WindPower, "daily": days,
		"report_time": localTime(v.ReportTime), "forecast_time": localTime(v.ForecastTime), "crawled_at": localTime(v.CrawledAt),
	}, true
}
