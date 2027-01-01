package handler

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"pft.local/codex-pro/internal/domain"
	m "pft.local/codex-pro/internal/middleware"
)

// query 按入口白名单解析查询串，拒绝重复参数及无法解码的输入。
func query(c *gin.Context, names ...string) (url.Values, bool) {
	q, e := url.ParseQuery(c.Request.URL.RawQuery)
	if e != nil {
		m.Fail(c, 40000, "查询串无法解码，请检查 URL 转义和分隔符")
		return nil, false
	}
	for key, v := range q {
		if !slices.Contains(names, key) {
			m.Fail(c, 40000, "查询参数不受支持，允许的字段为 "+strings.Join(names, ", "))
			return nil, false
		}
		if len(v) != 1 {
			m.Fail(c, 40000, key+" 只能传一次")
			return nil, false
		}
		if key == "date" || strings.HasSuffix(key, "_date") {
			v[0] = domain.Date(v[0])
			if v[0] == "" {
				m.Fail(c, 40000, key+" 必须是有效日期，格式为 YYYYMMDD 或 YYYY-MM-DD")
				return nil, false
			}
		}
	}
	if q.Has("end_date") && q.Get("start_date") > q.Get("end_date") {
		m.Fail(c, 40000, "end_date 不能早于 start_date")
		return nil, false
	}
	return q, true
}

func pageError(c *gin.Context, page, limit uint32) {
	if page == 0 {
		m.Fail(c, 40000, "page 必须是 1 至 4294967295 的十进制整数")
		return
	}
	m.Fail(c, 40000, fmt.Sprintf("page_size 必须是 1 至 %d 的十进制整数", limit))
}

// value 保留可选参数的存在性，使缺省和显式空值可以分别校验。
func value(q url.Values, k string) *string {
	if values := q[k]; len(values) == 1 {
		return &values[0]
	}
	return nil
}

// boolean 按标准库规则解析布尔查询参数，未提供时使用调用方默认值。
func boolean(q url.Values, k string, def bool) (bool, error) {
	if !q.Has(k) {
		return def, nil
	}
	return strconv.ParseBool(q.Get(k))
}

// id 将路径参数转换为非零本地编号，拒绝非法编号并以零通知处理器停止。
func id(c *gin.Context) uint64 {
	v, e := strconv.ParseUint(c.Param("id"), 10, 64)
	if e != nil || v == 0 {
		m.Fail(c, 40000, "路径参数 id 必须是大于 0 的十进制整数，不能超过 uint64 上限")
		return 0
	}
	return v
}
