package application

import (
	"context"
	"io"
	"log/slog"
	"mime"
	"strings"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/domain"
	"pft.local/codex-pro/internal/platform"
)

// Delivery 表示通过首帧检查后可向前端交付的下载流。
type Delivery struct {
	requestID string
	Head      *api.DownloadHead
	stream    Stream[*api.DownloadPart]
}

// HasBody 仅允许完整或部分内容响应继续读取图片块。
func (d Delivery) HasBody() bool { return d.Head.Status == 200 || d.Head.Status == 206 }

// Open 校验下载首帧，对无正文的状态额外确认流已正常结束。
func (g *Gateway) Open(ctx context.Context, who Caller, request *api.DownloadRequest) (Delivery, int, string) {
	stream, err := g.Download(ctx, who, request)
	if err != nil {
		return Delivery{}, g.ErrorCode(err), "建立文件流失败，" + streamReason(g.ErrorCode(err))
	}
	first, err := stream.Recv()
	if err != nil && err != io.EOF {
		return Delivery{}, g.ErrorCode(err), "读取下载首帧失败，" + streamReason(g.ErrorCode(err))
	}
	head := first.GetHead()
	if !validHead(head) {
		return Delivery{}, 50200, "下载首帧缺失或状态、长度、文件类型不符合协议"
	}
	d := Delivery{requestID: who.ID, Head: head, stream: stream}
	if !d.HasBody() {
		if _, err := stream.Recv(); err != io.EOF {
			return Delivery{}, 50200, "无正文下载响应未正常结束"
		}
	}
	return d, 0, ""
}

// CopyTo 逐块写入下游，短写、超长和提前结束均作为传输失败。
func (d Delivery) CopyTo(dst io.Writer) error {
	pending := domain.Transfer{Remaining: d.Head.GetContentLength()}
	for {
		part, err := d.stream.Recv()
		if err == io.EOF && pending.Complete() {
			return nil
		}
		buf := part.GetChunk()
		if err != nil || !pending.Accept(len(buf)) {
			slog.Error("下载分块读取或长度校验失败", "request_id", d.requestID, "remaining", pending.Remaining, "chunk_bytes", len(buf), "cause", platform.Cause(err))
			return io.ErrUnexpectedEOF
		}
		n, err := dst.Write(buf)
		if err != nil {
			return err
		}
		if n != len(buf) {
			return io.ErrShortWrite
		}
	}
}

// validHead 按 HTTP 状态检查重定向域名、缓存标识、文件长度及分段类型。
func validHead(h *api.DownloadHead) bool {
	switch h.GetStatus() {
	case 302:
		return strings.HasPrefix(h.GetLocation(), "https://www.bing.com/")
	case 304:
		return h.GetEtag() != ""
	case 412:
		return true
	case 416:
		return strings.HasPrefix(h.GetContentRange(), "bytes */")
	case 200, 206:
		if !h.LastModified.IsValid() ||
			h.GetEtag() == "" ||
			domain.Date(h.GetDate()) == "" ||
			h.GetResolutionTag() == "" ||
			h.GetContentLength() < 1 {
			return false
		}
		kind, params, e := mime.ParseMediaType(h.GetContentType())
		if e != nil {
			return false
		}
		if h.Status == 200 {
			return kind == "image/jpeg"
		}
		return kind == "image/jpeg" && strings.HasPrefix(h.GetContentRange(), "bytes ") || kind == "multipart/byteranges" && params["boundary"] != ""
	}
	return false
}

func streamReason(code int) string {
	switch code {
	case 40100:
		return "登录凭据缺失或已失效"
	case 40400:
		return "图片不存在或文件不可用"
	case 50300:
		return "数据服务不可用或等待超时"
	default:
		return "数据服务未返回有效文件"
	}
}
