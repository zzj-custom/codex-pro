package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"codex-pro/internal/pkg"
)

type Claims struct {
	UID     uint64 `json:"uid"`
	Email   string `json:"email"`
	JTI     string `json:"jti"`
	Issuer  string `json:"iss"`
	Issued  int64  `json:"iat"`
	Expires int64  `json:"exp"`
}

func (a Auth) mac(s string) []byte {
	h := hmac.New(sha256.New, []byte(a.Config.JWTSecret))
	h.Write([]byte(s))
	return h.Sum(nil)
}

// 令牌固定使用 HS256，严格匹配服务签发的 JOSE 头，拒绝客户端指定其他算法。
const jwtHeader = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"

var b64 = base64.RawURLEncoding.Strict()

func (a Auth) sign(c Claims) string {
	raw, _ := json.Marshal(c)
	body := jwtHeader + "." + b64.EncodeToString(raw)
	return body + "." + b64.EncodeToString(a.mac(body))
}

// Authenticate 先验证原始头部与载荷的签名，再反序列化用户信息。
// 校验签发者、签发时间、过期时间和会话标识，最后确认服务端仍认可该会话。
func (a Auth) Authenticate(ctx context.Context, token string) (Claims, error) {
	var c Claims
	body, signature, ok := strings.CutLast(token, ".")
	payload, validHeader := strings.CutPrefix(body, jwtHeader+".")
	if !ok || !validHeader || strings.Contains(payload, ".") {
		return c, pkg.Unauthorized
	}
	sig, err := b64.DecodeString(signature)
	if err != nil || !hmac.Equal(sig, a.mac(body)) {
		return c, pkg.Unauthorized
	}
	raw, err := b64.DecodeString(payload)
	now := time.Now().Unix()
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Issuer != a.Config.JWTIssuer ||
		c.Expires <= now || c.Issued > now || c.UID == 0 || c.JTI == "" {
		return c, pkg.Unauthorized
	}
	uid, err := a.Cache.Get(ctx, "auth:token:"+c.JTI)
	if err != nil {
		cacheError(ctx, err)
	} else if uid != "" && uid != strconv.FormatUint(c.UID, 10) {
		return c, pkg.Unauthorized
	}
	// Redis 故障期间可能已发生登出，缓存中的旧会话仍需经过数据库确认。
	return c, a.Store.CheckSession(ctx, c.JTI, c.UID)
}

// Logout 先撤销数据库会话，再按用户 ID 清除缓存。即使 Redis 暂时不可用，旧令牌也无法再次通过校验。
func (a Auth) Logout(ctx context.Context, c Claims) error {
	if err := a.Store.Revoke(ctx, c.JTI); err != nil {
		return err
	}
	cacheError(ctx, a.Cache.Remove(ctx, "auth:token:"+c.JTI, strconv.FormatUint(c.UID, 10)))
	return nil
}
