package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
)

type Mailer interface {
	Send(context.Context, string, string, time.Duration) error
}

type Auth struct {
	Config config.Auth
	Store  repository.Store
	Cache  repository.Cache
	Mail   Mailer
}

type cachedCode struct {
	ID   uint64 `json:"db_id"`
	Hash string `json:"code_hash"`
}

// digest 把用途和标准化邮箱纳入 HMAC 输入，避免相同验证码在不同邮箱下产生相同摘要。
// 密钥仅来自服务端环境变量，轮换密钥会同时使旧登录凭证和未消费的验证码失效。
func (a Auth) digest(email, code string) string {
	return hex.EncodeToString(a.mac("login:" + email + ":" + code))
}

func cacheError(ctx context.Context, err error) {
	if err != nil {
		pkg.Log(ctx).Warn("Redis unavailable, using MySQL", "type", fmt.Sprintf("%T", err))
	}
}

type Sent struct {
	Expires int64 `json:"expires_in"`
	Resend  int64 `json:"resend_after"`
}

// Send 先申请 Redis 冷却锁，再由数据库事务检查上次发送时间。缓存故障允许继续，
// 数据库失败则禁止发信，保证用户收到的验证码有可供核验的持久化记录。
func (a Auth) Send(ctx context.Context, email, ip string) (Sent, error) {
	cfg := a.Config
	log := pkg.Log(ctx).With("email", email[:1]+"***")
	reserved, err := a.Cache.Reserve(ctx, "vc:resend:"+email, pkg.ID(), cfg.CodeResendInterval)
	cacheError(ctx, err)
	if !reserved && err == nil {
		return Sent{}, pkg.Limited
	}
	// 均匀采样 [0, 900000) 后平移到六位数字区间，不使用取模或可预测的伪随机数。
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return Sent{}, err
	}
	plain := strconv.Itoa(100000 + int(n.Int64()))
	c := model.EmailCode{
		Email:     email,
		Code:      a.digest(email, plain),
		Scene:     "login",
		ExpiredAt: time.Now().Add(cfg.CodeTTL),
		SendIP:    ip,
	}
	if err = a.Store.Issue(ctx, &c, cfg.CodeResendInterval); err != nil {
		return Sent{}, err
	}
	raw, _ := json.Marshal(cachedCode{c.ID, c.Code})
	key := "vc:login:" + email
	cacheError(ctx, a.Cache.Set(ctx, key, string(raw), time.Until(c.ExpiredAt)))
	if err = a.Mail.Send(ctx, email, plain, cfg.CodeTTL); err != nil {
		log.Error("SMTP delivery failed", "error_type", fmt.Sprintf("%T", err))
		// 发送失败时客户端可能已经断开。清理使用独立的短超时，并根据记录 ID 和缓存原值删除，
		// 防止旧请求延迟结束时误删稍后生成的新验证码。
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if e := a.Store.Invalidate(cleanup, c.ID); e != nil {
			log.Error("code invalidation failed", "id", c.ID)
		}
		cacheError(cleanup, a.Cache.Remove(cleanup, key, string(raw)))
		return Sent{}, pkg.Upstream
	}
	log.Info("verification email sent")
	return Sent{int64(cfg.CodeTTL.Seconds()), int64(cfg.CodeResendInterval.Seconds())}, nil
}

type Profile struct {
	ID       uint64 `json:"id"`
	Email    string `json:"email"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

type Login struct {
	AccessToken string  `json:"access_token"`
	TokenType   string  `json:"token_type"`
	Expires     int64   `json:"expires_in"`
	New         bool    `json:"is_new_user"`
	User        Profile `json:"user"`
}

// Login 首先以常量时间对比 Redis 摘要。缓存命中仍需进入事务确认有效期及消费状态，
// 以防并发重放。缓存缺失、过期或与数据库记录不一致时，由数据库决定校验结果。
func (a Auth) Login(ctx context.Context, email, code, ip string) (Login, error) {
	cfg := a.Config
	digest := a.digest(email, code)
	key := "vc:login:" + email
	raw, e := a.Cache.Get(ctx, key)
	cacheError(ctx, e)
	var cached cachedCode
	if e != nil || json.Unmarshal([]byte(raw), &cached) != nil {
		cached = cachedCode{}
	}
	hit := hmac.Equal([]byte(cached.Hash), []byte(digest))
	now := time.Now()
	session := model.Session{JTI: pkg.ID(), ExpiresAt: now.Add(cfg.AccessTokenTTL)}
	v, err := a.Store.Verify(ctx, repository.LoginAttempt{
		Email:       email,
		IP:          ip,
		Digest:      digest,
		MaxAttempts: cfg.MaxVerifyAttempts,
		CachedID:    cached.ID,
		CachedHash:  cached.Hash,
		CachedMatch: hit,
	}, &session)
	log := pkg.Log(ctx).With("email", email[:1]+"***", "redis_hit", v.MatchedCache)
	// 计数键带上验证码主键，上一轮的错误次数不会影响重新发送后的新验证码。
	attempts := "vc:attempts:" + email + ":" + strconv.FormatUint(v.CodeID, 10)
	if v.CodeID != 0 && (err == pkg.InvalidCode || err == pkg.TooMany) {
		cacheError(ctx, a.Cache.Increment(ctx, attempts, cfg.CodeTTL))
	}
	if err == nil || err == pkg.TooMany || err == pkg.Forbidden {
		if raw != "" && cached.ID == v.CodeID {
			cacheError(ctx, a.Cache.Remove(ctx, key, raw))
		}
		if n, e := a.Cache.Get(ctx, attempts); e == nil && n != "" {
			cacheError(ctx, a.Cache.Remove(ctx, attempts, n))
		}
	}
	if err != nil {
		log.Warn("login rejected")
		return Login{}, err
	}
	u := v.User
	token := a.sign(Claims{u.ID, email, session.JTI, cfg.JWTIssuer, now.Unix(), session.ExpiresAt.Unix()})
	cacheError(ctx, a.Cache.Set(ctx, "auth:token:"+session.JTI, strconv.FormatUint(u.ID, 10), cfg.AccessTokenTTL))
	log.Info("login succeeded", "user_id", u.ID, "new_user", v.New)
	return Login{
		AccessToken: token,
		TokenType:   "Bearer",
		Expires:     int64(cfg.AccessTokenTTL.Seconds()),
		New:         v.New,
		User:        Profile{ID: u.ID, Email: email, Nickname: u.Nickname, Avatar: u.Avatar},
	}, nil
}
