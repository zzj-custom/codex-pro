package crawler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

type Client struct {
	Config config.Crawler
	HTTP   *http.Client
}

// New 复用同一 HTTP 连接池，限制单个上游占用的连接数。Timeout 覆盖建连、读取响应头及读取正文。
func New(c config.Crawler) Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxConnsPerHost = 8
	transport.MaxIdleConnsPerHost = 4
	return Client{c, &http.Client{Transport: transport, Timeout: c.HTTPTimeout}}
}

// get 在每次尝试结束时关闭响应体。回调必须在返回前读完所需数据，不能把 Body 交给后台任务。
// 404 表示当前候选地址不可用，直接进入下一种分辨率，网络故障与其他错误按配置退避重试。
func (c Client) get(ctx context.Context, link string, read func(*http.Response) error) error {
	return pkg.Retry(ctx, c.Config.RetryCount, c.Config.RetryBackoff, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		if err != nil {
			return fmt.Errorf("%w: invalid upstream URL", pkg.Permanent)
		}
		req.Header.Set("User-Agent", c.Config.UserAgent)
		req.Header.Set("Referer", req.URL.Scheme+"://"+req.URL.Host+"/")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			// url.Error 含完整请求地址。任务失败原因会写入日志和数据库，只保留错误类型。
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("upstream request failed: %T", errors.Unwrap(err))
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if resp.StatusCode == http.StatusNotFound {
				return fmt.Errorf("%w: 404", pkg.Permanent)
			}
			return fmt.Errorf("upstream HTTP %d", resp.StatusCode)
		}
		return read(resp)
	})
}

func (c Client) json(ctx context.Context, link string, out any) ([]byte, error) {
	var raw []byte
	err := c.get(ctx, link, func(resp *http.Response) error {
		var err error
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	})
	return raw, err
}

// Bing 仅解析首条元数据，保留该条的原始 JSON 以便追溯。
// 从配置地址提取源站，再用 urlbase 拼出 UHD 地址，避免误用上游默认返回的低分辨率 url。
func (c Client) Bing(ctx context.Context) (model.Image, error) {
	var im model.Image
	u, err := url.Parse(c.Config.Bing.APIURL)
	if err != nil {
		return im, errors.New("invalid Bing API URL")
	}
	params := u.Query()
	params.Set("format", "js")
	params.Set("n", "1")
	params.Set("idx", strconv.Itoa(c.Config.Bing.Idx))
	params.Set("mkt", c.Config.Bing.Mkt)
	u.RawQuery = params.Encode()
	var data struct{ Images []json.RawMessage }
	if _, err = c.json(ctx, u.String(), &data); err != nil {
		return im, err
	}
	if len(data.Images) == 0 {
		return im, errors.New("empty Bing response")
	}
	var b struct{ StartDate, FullStartDate, URLBase, Title, Copyright, CopyrightLink string }
	if err = json.Unmarshal(data.Images[0], &b); err != nil {
		return im, err
	}
	date, err := pkg.Date(b.StartDate)
	if err != nil || !strings.HasPrefix(b.URLBase, "/") || strings.HasPrefix(b.URLBase, "//") {
		return im, errors.New("invalid Bing metadata")
	}
	return model.Image{
		BingDate:      date,
		FullStartDate: b.FullStartDate,
		Title:         b.Title,
		Copyright:     b.Copyright,
		CopyrightLink: b.CopyrightLink,
		URLBase:       b.URLBase,
		UHDURL:        u.Scheme + "://" + u.Host + b.URLBase + "_UHD.jpg",
		RawJSON:       string(data.Images[0]),
		CrawledAt:     time.Now(),
	}, nil
}

// Quote 兼容 date 和 dateline 两种日期字段，保留服务方实际发布的日期。
// love 在不同响应中可能为数字或字符串，先保存原始 JSON 再统一转为字符串。
func (c Client) Quote(ctx context.Context) (model.DailyQuote, error) {
	var q model.DailyQuote
	var data struct {
		Date, Dateline, Content, Note, Translation, Author, Caption, Picture, Picture2, TTS string
		Love                                                                                json.RawMessage
	}
	raw, err := c.json(ctx, c.Config.Iciba.APIURL, &data)
	if err != nil {
		return q, err
	}
	if data.Date == "" {
		data.Date = data.Dateline
	}
	date, err := pkg.Date(data.Date)
	if err != nil || data.Content == "" || data.Note == "" {
		return q, errors.New("incomplete quote")
	}
	return model.DailyQuote{
		QuoteDate:    date,
		Content:      data.Content,
		Note:         data.Note,
		Translation:  data.Translation,
		Author:       data.Author,
		Caption:      data.Caption,
		Picture:      data.Picture,
		Picture2:     data.Picture2,
		TTS:          data.TTS,
		LikeCountRaw: strings.Trim(string(data.Love), "\""),
		Source:       "iciba",
		RawJSON:      string(raw),
		CrawledAt:    time.Now(),
	}, nil
}
