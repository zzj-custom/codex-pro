package middleware

import (
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

// bucket 的地址标识一个窗口，旧窗口出队时不能删除同名键的新额度。
type bucket struct {
	key   string
	until time.Time
	used  int
}

// limiter 保护跨请求共享的额度表及清理时间。
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	order   []*bucket
}

// allow 在受保护的时间窗口内为限流键分配一次请求额度。
func (l *limiter) allow(key string, max int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire(now)
	b := l.buckets[key]
	if b == nil || !now.Before(b.until) {
		b = &bucket{key: key, until: now.Add(time.Hour)}
		l.buckets[key] = b
		l.order = append(l.order, b)
	}
	if b.used >= max {
		return false
	}
	b.used++
	return true
}

// expire 按固定的一小时有效期顺序淘汰旧键，单次回收有界，避免大批到期时阻塞整个入口。
// 即使时钟并发取值有微小乱序，allow 也会独立检查目标键的真实截止时间。
func (l *limiter) expire(now time.Time) {
	for range min(8, len(l.order)) {
		head := l.order[0]
		if now.Before(head.until) {
			return
		}
		if l.buckets[head.key] == head {
			delete(l.buckets, head.key)
		}
		l.order[0] = nil
		l.order = l.order[1:]
	}
}

// Limits 按入口与客户端地址限制请求速率，超额时提前结束处理。
func Limits(ratePerSecond int) gin.HandlerFunc {
	limit := rate.NewLimiter(rate.Limit(ratePerSecond), ratePerSecond)
	perHour := map[string]int{"/api/v1/auth/email-codes": 20, "/api/v1/auth/login": 120, "/api/v1/weather/ws": 120}

	l := limiter{buckets: make(map[string]*bucket)}
	return func(c *gin.Context) {
		path := c.FullPath()
		n := perHour[path]
		if !limit.Allow() {
			Fail(c, 42900, "网关每秒请求额度已用完，请稍后再试")
			return
		}
		if n > 0 && !l.allow(path+c.ClientIP(), n, time.Now()) {
			Fail(c, 42900, "当前地址已达到该接口每小时请求上限")
		}
	}
}
