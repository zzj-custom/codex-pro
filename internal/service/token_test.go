package service

import (
	"strings"
	"testing"
	"time"

	"codex-pro/internal/config"
	"codex-pro/internal/pkg"
)

// 无效令牌必须在访问缓存和数据库之前被拒绝，因此这里故意不提供后端依赖。
func TestRejectInvalidJWT(t *testing.T) {
	a := Auth{Config: config.Auth{JWTSecret: strings.Repeat("x", 32), JWTIssuer: "test"}}
	now := time.Now().Unix()
	for _, claims := range []Claims{
		{UID: 1, JTI: "one", Issuer: "test", Issued: now - 60, Expires: now - 1},
		{UID: 1, JTI: "one", Issuer: "other", Issued: now, Expires: now + 60},
		{UID: 1, JTI: "one", Issuer: "test", Issued: now + 60, Expires: now + 120},
		{UID: 1, Issuer: "test", Issued: now, Expires: now + 60},
	} {
		if _, err := a.Authenticate(t.Context(), a.sign(claims)); err != pkg.Unauthorized {
			t.Fatal("invalid token accepted")
		}
	}
}
