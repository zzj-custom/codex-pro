package repository

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

func loginCodes(db *gorm.DB, email string) *gorm.DB {
	return db.Model(&model.EmailCode{}).Where("email = ? AND scene = ?", email, "login")
}

// Issue 锁住该邮箱和场景的最新记录。在同一事务内检查冷却期、作废旧码并插入新码，
// 任何一步写入失败都会回滚，避免留下半完成的验证码状态。
func (s Store) Issue(ctx context.Context, code *model.EmailCode, interval time.Duration) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var prev model.EmailCode
		err := loginCodes(tx, code.Email).Clauses(clause.Locking{Strength: "UPDATE"}).Order("id DESC").Take(&prev).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && time.Since(prev.CreatedAt) < interval {
			return pkg.Limited
		}
		if err := loginCodes(tx, code.Email).Where("status = ?", model.Active).
			Update("status", model.Invalid).Error; err != nil {
			return err
		}
		return tx.Create(code).Error
	})
}

func (s Store) Invalidate(ctx context.Context, id uint64) error {
	return s.DB.WithContext(ctx).Model(&model.EmailCode{}).
		Where("id = ? AND status = ?", id, model.Active).
		Update("status", model.Invalid).Error
}

type Verification struct {
	User         model.User
	New          bool
	CodeID       uint64
	MatchedCache bool
}

// LoginAttempt 汇总一次登录所需的校验材料。Digest 是对用户本次输入计算的摘要。
// 缓存结果只有在记录 ID 和摘要均与数据库一致时才可采用。
type LoginAttempt struct {
	Email, IP, Digest string
	CachedID          uint64
	CachedHash        string
	CachedMatch       bool
	MaxAttempts       int
}

// Verify 使用数据库事务串行化同一验证码的校验、计数和消费，避免多个请求同时登录成功。
func (s Store) Verify(ctx context.Context, in LoginAttempt, session *model.Session) (Verification, error) {
	email, ip := in.Email, in.IP
	var v Verification
	// 事务回调返回错误会导致回滚。业务拒绝先暂存到 failure，确保错误计数或禁用状态处理完成后再返回。
	var failure error
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var c model.EmailCode
		err := loginCodes(tx, email).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("status = ? AND used_at IS NULL AND expired_at > ?", model.Active, time.Now()).
			Order("id DESC").Take(&c).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return pkg.InvalidCode
		}
		if err != nil {
			return err
		}
		v.CodeID = c.ID
		// 旧缓存可能来自已被作废的上一条验证码。数据库版本不匹配时必须重新核验。
		v.MatchedCache = c.ID == in.CachedID && hmac.Equal([]byte(c.Code), []byte(in.CachedHash))
		valid := in.CachedMatch
		if !v.MatchedCache {
			valid = hmac.Equal([]byte(c.Code), []byte(in.Digest))
		}
		// 等待行锁也可能耗尽验证码剩余时间，因此获得锁后要重新判断有效期。
		now := time.Now()
		if !now.Before(c.ExpiredAt) {
			return pkg.InvalidCode
		}
		q := tx.Model(&model.EmailCode{}).Where("id = ? AND status = ? AND used_at IS NULL", c.ID, model.Active)
		if !valid {
			failure = pkg.InvalidCode
			c.AttemptCount++
			if c.AttemptCount >= in.MaxAttempts {
				c.Status = model.Locked
				failure = pkg.TooMany
			}
			return q.Updates(map[string]any{"attempt_count": c.AttemptCount, "status": c.Status}).Error
		}
		// 条件更新是一次性消费的边界。只有本次确实修改了一条有效记录，才能继续创建账号和会话。
		changed := q.Updates(map[string]any{"status": model.Used, "used_at": now})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return pkg.InvalidCode
		}

		// 消费、自动注册和创建会话共享事务。若数据库异常导致会话创建失败，用户可以使用原验证码重试。
		u := &v.User
		lookup := func() error { return tx.Where("email = ?", email).Take(u).Error }
		err = lookup()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			name, _, _ := strings.Cut(email, "@")
			*u = model.User{Email: email, Nickname: name, Status: 1, LastLoginAt: now, LastLoginIP: ip}
			err = tx.Create(u).Error
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				*u = model.User{}
				err = lookup()
			} else {
				v.New = err == nil
			}
		}
		if err != nil {
			return err
		}
		if u.Status != 1 {
			failure = pkg.Forbidden
			return nil
		}
		if !v.New {
			if err = tx.Model(u).Updates(map[string]any{"last_login_at": now, "last_login_ip": ip}).Error; err != nil {
				return err
			}
		}
		session.UserID = u.ID
		return tx.Create(session).Error
	})
	if err != nil {
		return v, err
	}
	return v, failure
}

// CheckSession 联查账号状态和会话有效期。管理员禁用账号、软删除用户或主动退出后，
// 即使旧 JWT 签名仍然正确，也不能再调用受保护的接口。
func (s Store) CheckSession(ctx context.Context, id string, uid uint64) error {
	var count int64
	err := s.DB.WithContext(ctx).Model(&model.Session{}).
		Joins("JOIN codex_user u ON u.id = codex_session.user_id").
		Where("jti = ? AND user_id = ? AND expires_at > ? AND u.status = 1 AND u.deleted_at IS NULL", id, uid, time.Now()).
		Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return pkg.Unauthorized
	}
	return nil
}

func (s Store) Revoke(ctx context.Context, id string) error {
	return s.DB.WithContext(ctx).Where("jti = ?", id).Delete(&model.Session{}).Error
}
