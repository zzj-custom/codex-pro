package handler

import (
	"strings"

	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/domain"
	m "pft.local/codex-pro/internal/middleware"
)

// News 按摘要和详情各自的分页上限校验查询。
func (h Handler) News(c *gin.Context) {
	details := strings.HasSuffix(c.FullPath(), "/details")
	q, ok := query(c, "page", "page_size", "start_date", "end_date")
	def, limit := uint32(20), uint32(100)
	if details {
		def, limit = 5, 10
	}
	p, size, valid := domain.Page(q, def, limit)
	if !ok {
		return
	}
	if !valid {
		pageError(c, p, limit)
		return
	}
	req := &api.NewsListRequest{
		Page:      &p,
		PageSize:  &size,
		StartDate: value(q, "start_date"),
		EndDate:   value(q, "end_date"),
	}
	if details {
		call(c, h.Client.ListNewsDetails, req, false)
	} else {
		call(c, h.Client.ListNews, req, false)
	}
}

// NewsById 仅按本地编号读取一篇新闻，拒绝额外查询参数。
func (h Handler) NewsById(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		m.Fail(c, 40000, "单篇新闻只接受路径中的 id，请移除查询参数")
		return
	}
	if n := id(c); n != 0 {
		call(c, h.Client.GetNews, &api.NewsId{Id: n}, false)
	}
}
