package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
	"codex-pro/internal/service"
)

type API struct {
	Weather *WeatherStream
	Auth    service.Auth
	Content *service.Content
}

type credentials struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

var digits = regexp.MustCompile("^[0-9]{6}$")

// parse 共用发码和登录的邮箱规范化逻辑。拒绝带显示名的地址以及拼接的多个 JSON 对象。
// 验证码以字符串接收，严格要求六位 ASCII 数字。
func parse(c *gin.Context, login bool) (credentials, bool) {
	var in credentials
	dec := json.NewDecoder(c.Request.Body)
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		pkg.Reply(c, nil, pkg.BadInput)
		return in, false
	}
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	addr, err := mail.ParseAddress(in.Email)
	local, _, _ := strings.Cut(in.Email, "@")
	if err != nil || addr.Address != in.Email || len(in.Email) > 128 || len(local) > 64 ||
		login && !digits.MatchString(in.Code) {
		pkg.Reply(c, nil, pkg.BadInput)
		return in, false
	}
	return in, true
}

func (a API) Send(c *gin.Context) {
	in, ok := parse(c, false)
	if !ok {
		return
	}
	data, err := a.Auth.Send(c.Request.Context(), in.Email, c.ClientIP())
	pkg.Reply(c, data, err)
}

func (a API) Login(c *gin.Context) {
	in, ok := parse(c, true)
	if !ok {
		return
	}
	data, err := a.Auth.Login(c.Request.Context(), in.Email, in.Code, c.ClientIP())
	if err == nil {
		c.Set("user_id", data.User.ID)
	}
	pkg.Reply(c, data, err)
}

func (a API) Logout(c *gin.Context) {
	err := a.Auth.Logout(c.Request.Context(), c.MustGet("claims").(service.Claims))
	pkg.Reply(c, gin.H{}, err)
}

func positiveID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		pkg.Reply(c, nil, pkg.BadInput)
		return 0, false
	}
	return id, true
}

func date(c *gin.Context, k string) (string, error) {
	if v, ok := c.GetQuery(k); ok {
		return pkg.Date(v)
	}
	return "", nil
}

// List 先校验分页和日期范围，再将日期统一成 YYYYMMDD。固定八位日期可直接按字符串比较，
// 避免在数据库字段上调用日期转换函数导致索引失效。
func (a API) List(c *gin.Context) {
	page, e1 := strconv.ParseUint(c.DefaultQuery("page", "1"), 10, 32)
	size, e2 := strconv.ParseUint(c.DefaultQuery("page_size", "20"), 10, 8)
	start, e3 := date(c, "start_date")
	end, e4 := date(c, "end_date")
	downloaded, e5 := strconv.ParseBool(c.DefaultQuery("only_downloaded", "true"))
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil ||
		page < 1 || size < 1 || size > 100 || end != "" && start > end {
		pkg.Reply(c, nil, pkg.BadInput)
		return
	}
	f := repository.Filter{
		Page:       int(page),
		Size:       int(size),
		Start:      start,
		End:        end,
		Keyword:    c.Query("keyword"),
		Downloaded: downloaded,
	}
	data, err := a.Content.List(c.Request.Context(), c.GetUint64("user_id"), f)
	pkg.Reply(c, data, err)
}

func (a API) Detail(c *gin.Context) {
	id, ok := positiveID(c)
	if !ok {
		return
	}
	data, err := a.Content.Detail(c.Request.Context(), c.GetUint64("user_id"), id)
	pkg.Reply(c, data, err)
}

// SetLike 由路由层完成身份校验。PUT 设置为已赞，DELETE 设置为未赞，两种操作均可安全重试。
func (a API) SetLike(c *gin.Context) {
	id, ok := positiveID(c)
	if !ok {
		return
	}
	data, err := a.Content.SetLike(c.Request.Context(), c.GetUint64("user_id"), id, c.Request.Method == http.MethodPut)
	pkg.Reply(c, data, err)
}

// Download 交给 ServeContent 处理范围请求、ETag 和修改时间协商。
// 只有返回完整或部分文件内容才增加下载次数，304、302 和失败请求不参与计数。
func (a API) Download(c *gin.Context) {
	id, ok := positiveID(c)
	if !ok {
		return
	}
	inline, err := strconv.ParseBool(c.DefaultQuery("inline", "false"))
	if err != nil {
		pkg.Reply(c, nil, pkg.BadInput)
		return
	}
	ctx := c.Request.Context()
	im, file, err := a.Content.Download(ctx, id)
	if err != nil {
		pkg.Reply(c, nil, err)
		return
	}
	if file == nil {
		c.Redirect(http.StatusFound, im.UHDURL)
		return
	}
	defer file.Close()
	mode := "attachment"
	if inline {
		mode = "inline"
	}
	name := fmt.Sprintf("bing_%s_%s.jpg", im.BingDate, im.ResolutionTag)
	c.Header("Content-Type", "image/jpeg")
	c.Header("Content-Disposition", fmt.Sprintf("%s; filename=%q", mode, name))
	c.Header("ETag", strconv.Quote(im.SHA256))
	http.ServeContent(c.Writer, c.Request, name, file.Modified, file)
	if status := c.Writer.Status(); (status == 200 || status == 206) && ctx.Err() == nil {
		a.Content.RecordDownload(ctx, id)
	}
}

// Quote 仅在显式传入 fallback_latest=true 时允许返回其他日期。缺省日期由服务层按业务时区计算。
func (a API) Quote(c *gin.Context) {
	d, e1 := date(c, "date")
	latest, e2 := strconv.ParseBool(c.DefaultQuery("fallback_latest", "false"))
	if e1 != nil || e2 != nil {
		pkg.Reply(c, nil, pkg.BadInput)
		return
	}
	data, err := a.Content.Quote(c.Request.Context(), d, latest)
	if err == pkg.Missing {
		err = &pkg.Problem{Code: 40400, Message: "该日期暂无每日一言"}
	}
	pkg.Reply(c, data, err)
}
