package router_test

import (
	"strings"
	"testing"
	"time"

	"codex-pro/internal/model"
)

func TestExpiredCode(t *testing.T) {
	f := setup(t)
	f.call(t, "POST", "/auth/email-codes", address, "", 200)
	// 保留 Redis 中的正确摘要，确保已过期的数据库记录不能被缓存重新激活。
	err := f.db.Model(&model.EmailCode{}).Where("status = ?", model.Active).
		Update("expired_at", time.Now().Add(-time.Minute)).Error
	if err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", "/auth/login", credentials(f.mail.code), "", 400)
}

func TestDisabledUser(t *testing.T) {
	f := setup(t)
	f.image(t)
	token := f.login(t)
	if err := f.db.Model(&model.User{}).Where("id = ?", 1).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	f.call(t, "PUT", "/images/1/like", "", token, 401)
	// 可选登录接口遇到失效令牌时仍返回公开信息。
	f.call(t, "GET", "/images/1", "", token, 200)
}

func TestValidationAndRateLimits(t *testing.T) {
	f := setup(t)
	f.call(t, "GET", "/images/not-a-number/download", "", "", 400)
	f.call(t, "GET", "/images/1/download?inline=maybe", "", "", 400)
	f.call(t, "PUT", "/images/0/like", "", f.login(t), 400)
	f.call(t, "POST", "/auth/login", strings.Repeat("x", (2<<20)+1), "", 400)
	f.call(t, "GET", "/unknown", "", "", 404)
	for i := 1; i < 20; i++ {
		f.call(t, "POST", "/auth/email-codes", "{}", "", 400)
	}
	f.call(t, "POST", "/auth/email-codes", "{}", "", 429)
}
