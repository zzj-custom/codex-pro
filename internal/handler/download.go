package handler

import (
	"context"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/api"
	m "pft.local/codex-pro/internal/middleware"
	"pft.local/codex-pro/internal/platform"
)

// Download 处理条件请求和区间下载，仅在写完正文且上下文仍有效时登记计数。
func (h Handler) Download(c *gin.Context) {
	q, ok := query(c, "inline")
	inline, e := boolean(q, "inline", false)
	if !ok {
		return
	}
	if e != nil {
		m.Fail(c, 40000, "inline 必须是布尔值，如 true 或 false")
		return
	}
	n := id(c)
	if n == 0 {
		return
	}
	ctx, end := context.WithTimeout(c.Request.Context(), h.Config.GRPC.DownloadTimeout)
	defer end()
	who := caller(c, true)
	who.RequireLogin = h.Config.Server.DownloadAuth
	delivery, code, detail := h.Client.Open(ctx, who, downloadRequest(c, n))
	if code != 0 {
		m.Fail(c, code, detail)
		return
	}
	writeHeaders(c, delivery.Head, inline)
	if !delivery.HasBody() {
		return
	}
	if err := delivery.CopyTo(c.Writer); err != nil {
		slog.Warn("文件流交付中断，未计数", "request_id", who.ID, "image_id", n, "sent_bytes", c.Writer.Size(), "expected_bytes", delivery.Head.GetContentLength(), "cause", platform.Cause(err))
		panic(http.ErrAbortHandler)
	}
	if ctx.Err() == nil {
		h.Queue.Count(n)
	}
}

// downloadRequest 提取允许透传的范围及缓存协商头，不向内部服务复制任意客户端头。
func downloadRequest(c *gin.Context, n uint64) *api.DownloadRequest {
	header := func(k string) *string { return new(c.GetHeader(k)) }
	return &api.DownloadRequest{
		Id:                n,
		Range:             header("Range"),
		IfRange:           header("If-Range"),
		IfModifiedSince:   header("If-Modified-Since"),
		IfUnmodifiedSince: header("If-Unmodified-Since"),
		IfMatch:           header("If-Match"),
		IfNoneMatch:       header("If-None-Match"),
	}
}

// writeHeaders 根据下载首帧还原协商结果，只有文件响应会提前提交正文头。
func writeHeaders(c *gin.Context, head *api.DownloadHead, inline bool) {
	status := int(head.Status)
	file := status == 200 || status == 206
	for k, v := range map[string]string{
		"Location":      head.GetLocation(),
		"ETag":          head.GetEtag(),
		"Content-Range": head.GetContentRange(),
	} {
		if v != "" {
			c.Header(k, v)
		}
	}
	if head.LastModified != nil {
		c.Header("Last-Modified", head.LastModified.AsTime().UTC().Format(http.TimeFormat))
	}
	if !file {
		c.Status(status)
		return
	}
	fileHeaders(c, head, inline)
	c.Status(status)
	c.Writer.WriteHeaderNow()
}

// fileHeaders 构造安全文件名和展示方式，按实际分段类型返回长度与范围能力。
func fileHeaders(c *gin.Context, head *api.DownloadHead, inline bool) {
	mode := "attachment"
	if inline {
		mode = "inline"
	}
	name := fmt.Sprintf("bing_%s_%s.jpg", head.GetDate(), head.GetResolutionTag())
	c.Header("Content-Disposition", mime.FormatMediaType(mode, map[string]string{"filename": name}))
	c.Header("Content-Type", head.GetContentType())
	c.Header("Accept-Ranges", "bytes")
	c.Header("Content-Length", strconv.FormatInt(head.GetContentLength(), 10))
}
