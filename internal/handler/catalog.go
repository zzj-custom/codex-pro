package handler

import (
	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/domain"
	m "pft.local/codex-pro/internal/middleware"
)

// Image 校验本地图片编号并查询详情，允许匿名查看。
func (h Handler) Image(c *gin.Context) {
	if n := id(c); n != 0 {
		call(c, h.Client.GetImage, &api.ImageId{Id: n}, true)
	}
}

// Like 将 PUT 和 DELETE 分别转换为显式的点赞目标状态，避免重试反转结果。
func (h Handler) Like(c *gin.Context) {
	if n := id(c); n != 0 {
		call(c, h.Client.SetImageLike, &api.LikeRequest{ImageId: n, Liked: new(c.Request.Method == "PUT")}, true)
	}
}

// Images 解析分页、日期、关键词和下载状态，默认只列出已下载图片。
func (h Handler) Images(c *gin.Context) {
	q, ok := query(c, "page", "page_size", "start_date", "end_date", "keyword", "only_downloaded")
	p, size, valid := domain.Page(q, 20, 100)
	downloaded, e := boolean(q, "only_downloaded", true)
	if !ok {
		return
	}
	if !valid {
		pageError(c, p, 100)
		return
	}
	if e != nil {
		m.Fail(c, 40000, "only_downloaded 必须是布尔值，如 true 或 false")
		return
	}
	call(c, h.Client.ListImages, &api.ListImagesRequest{
		Page:           p,
		PageSize:       size,
		StartDate:      value(q, "start_date"),
		EndDate:        value(q, "end_date"),
		Keyword:        value(q, "keyword"),
		OnlyDownloaded: &downloaded,
	}, true)
}

// Quote 传递业务日期和回退意愿，由数据服务确认实际来源日期。
func (h Handler) Quote(c *gin.Context) {
	q, ok := query(c, "date", "fallback_latest")
	fallback, e := boolean(q, "fallback_latest", false)
	if !ok {
		return
	}
	if e != nil {
		m.Fail(c, 40000, "fallback_latest 必须是布尔值，如 true 或 false")
		return
	}
	call(c, h.Client.GetDailyQuote, &api.QuoteRequest{Date: value(q, "date"), FallbackLatest: fallback}, false)
}
