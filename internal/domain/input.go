// Package domain 维护网关的输入规则、下载长度约束与天气帧去重规则，不依赖传输框架。
package domain

import (
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Date 将合法的业务日期转换为八位数字，空值代表解析失败。
func Date(v string) string {
	layout := "20060102"
	if len(v) == 10 {
		layout = time.DateOnly
	}
	t, e := time.Parse(layout, v)
	if e != nil || t.Year() < 1000 {
		return ""
	}
	if len(v) == 8 {
		return v
	}
	return t.Format("20060102")
}

// Email 去除两端空白并统一大小写，拒绝带显示名或不合规的邮箱。
func Email(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	a, e := mail.ParseAddress(s)
	if e != nil || a.Address != s || len(s) > 128 || strings.IndexByte(s, '@') > 64 || strings.Count(s, "@") != 1 {
		return ""
	}
	return s
}

var Digits = regexp.MustCompile("^[0-9]+$")
var Area = regexp.MustCompile("^[1-9][0-9]{5}$")
var Code = regexp.MustCompile("^[0-9]{6}$")

// Address 校验地址字符与长度，允许留空以触发默认地区。
func Address(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= 128 && strings.IndexFunc(s, unicode.IsControl) < 0 && (!Digits.MatchString(s) || Area.MatchString(s))
}

// Page 将分页参数转换为正整数，缺省值和页长上限由具体用例提供。
func Page(q url.Values, size, limit uint32) (uint32, uint32, bool) {
	number, ok := pageValue(q, "page", 1)
	length, valid := pageValue(q, "page_size", size)
	return number, length, ok && valid && length <= limit
}

// pageValue 区分缺省值与非法值，拒绝零、负数和溢出。
func pageValue(q url.Values, key string, fallback uint32) (uint32, bool) {
	if !q.Has(key) {
		return fallback, true
	}
	v, err := strconv.ParseUint(q.Get(key), 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), v > 0
}
