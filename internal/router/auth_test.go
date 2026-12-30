package router_test

import (
	"strings"
	"testing"
	"time"

	"codex-pro/internal/model"
)

func TestEmailCodes(t *testing.T) {
	f := setup(t)
	f.call(t, "POST", "/auth/email-codes", `{"email":"bad"}`, "", 400)
	data := f.call(t, "POST", "/auth/email-codes", address, "", 200)
	if data["expires_in"] != float64(300) || data["resend_after"] != float64(60) ||
		len(data) != 2 || len(f.mail.code) != 6 {
		t.Fatal(data)
	}
	f.call(t, "POST", "/auth/email-codes", address, "", 429)
	var c model.EmailCode
	if f.db.First(&c).Error != nil || c.Email != "user@example.com" ||
		len(c.Code) != 64 || f.cache.data["vc:login:"+c.Email] == "" {
		t.Fatal("invalid dual storage")
	}
}

func TestEmailDeliveryFailure(t *testing.T) {
	f := setup(t)
	f.mail.err = offline
	f.call(t, "POST", "/auth/email-codes", address, "", 502)
	var c model.EmailCode
	if f.db.First(&c).Error != nil || c.Status != model.Invalid || f.cache.data["vc:login:"+c.Email] != "" {
		t.Fatal("failed email still usable")
	}
	f.call(t, "POST", "/auth/login", credentials(f.mail.code), "", 400)
}

func TestLoginFallbackAndReturningUser(t *testing.T) {
	f := setup(t)
	f.call(t, "POST", "/auth/login", credentials("12"), "", 400)
	for _, first := range []bool{true, false} {
		f.call(t, "POST", "/auth/email-codes", address, "", 200)
		if first {
			delete(f.cache.data, "vc:login:user@example.com")
		}
		data := f.call(t, "POST", "/auth/login", credentials(f.mail.code), "", 200)
		user := data["user"].(map[string]any)
		if data["is_new_user"] != first || user["nickname"] != "user" ||
			user["id"] != float64(1) || data["token_type"] != "Bearer" {
			t.Fatal("unexpected account")
		}
		f.call(t, "POST", "/auth/login", credentials(f.mail.code), "", 400)
		// 将冷却期推进到过去，模拟下次真实登录。
		delete(f.cache.data, "vc:resend:user@example.com")
		f.db.Model(&model.EmailCode{}).Where("scene = ?", "login").Update("created_at", time.Now().Add(-time.Hour))
	}
	for _, r := range f.logs {
		s := r.RequestBody + r.ResponseBody
		if strings.Contains(s, "user@example.com") || strings.Contains(s, f.mail.code) || strings.Contains(s, "eyJ") {
			t.Fatal("secrets logged")
		}
	}
}

func TestLoginConcurrent(t *testing.T) {
	f := setup(t)
	f.call(t, "POST", "/auth/email-codes", address, "", 200)
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- f.request("POST", "/auth/login", credentials(f.mail.code), "").Code }()
	}
	a, b := <-results, <-results
	if min(a, b) != 200 || max(a, b) != 400 {
		t.Fatal(a, b)
	}
}

func TestLoginLocksAfterFiveFailures(t *testing.T) {
	f := setup(t)
	f.call(t, "POST", "/auth/email-codes", address, "", 200)
	for range 4 {
		f.call(t, "POST", "/auth/login", credentials("000000"), "", 400)
	}
	f.call(t, "POST", "/auth/login", credentials("000000"), "", 429)
	f.call(t, "POST", "/auth/login", credentials(f.mail.code), "", 400)
	var c model.EmailCode
	if f.db.First(&c).Error != nil || c.Status != model.Locked || c.AttemptCount != 5 {
		t.Fatal("lockout not persisted")
	}
}

func TestLogout(t *testing.T) {
	f := setup(t)
	f.call(t, "POST", "/auth/logout", "", "", 401)
	token := f.login(t)
	f.call(t, "POST", "/auth/logout", "", token+"X", 401)
	f.cache.offline = true
	f.call(t, "POST", "/auth/logout", "", token, 200)
	f.cache.offline = false
	f.call(t, "POST", "/auth/logout", "", token, 401)
}

func TestRedisOffline(t *testing.T) {
	f := setup(t)
	f.cache.offline = true
	token := f.login(t)
	f.call(t, "POST", "/auth/email-codes", address, "", 429)
	f.call(t, "POST", "/auth/logout", "", token, 200)
}
