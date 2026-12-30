package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"codex-pro/internal/crawler"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
)

const (
	Beijing         = "110000"
	WeatherInterval = 10 * time.Minute
)

type WeatherSource interface {
	Geocode(context.Context, string) (string, error)
	Weather(context.Context, string, time.Time) (model.Weather, error)
}

type Weather struct {
	Store   repository.Store
	Cache   repository.WeatherCache
	Source  WeatherSource
	Timeout time.Duration
}

// 只在唯一的天气键里保留当前地址摘要，避免明文地址进入历史表或推送给其他连接。
type snapshot struct {
	AddressHash string        `json:"address_hash,omitempty"`
	Weather     model.Weather `json:"weather"`
}

func (s *Weather) read(ctx context.Context) (snapshot, error) {
	var current snapshot
	raw, err := s.Cache.Get(ctx, repository.WeatherKey)
	if err != nil {
		return current, pkg.WeatherUnavailable
	}
	if raw == "" {
		return current, nil
	}
	if json.Unmarshal([]byte(raw), &current) != nil ||
		!crawler.ValidAdcode(current.Weather.Adcode) || current.Weather.CrawledAt.IsZero() {
		return snapshot{}, pkg.WeatherUnavailable
	}
	return current, nil
}

type weatherTarget struct {
	address, code, hash string
}

func (t weatherTarget) matches(current snapshot) bool {
	return t.code != "" && t.code == current.Weather.Adcode || t.hash != "" && t.hash == current.AddressHash
}

// Select 仅在连接建立时选择地区。连接存续期间只读共享的最新值，不让旧连接反复抢回地区。
func (s *Weather) Select(ctx context.Context, address string) (model.Weather, error) {
	target := weatherTarget{address: address}
	switch {
	case address == "" || address == "北京" || address == "北京市":
		target.code = Beijing
	case crawler.ValidAdcode(address):
		target.code = address
	default:
		target.hash = fmt.Sprintf("%x", sha256.Sum256([]byte(address)))
	}
	return s.update(ctx, &target)
}

func (s *Weather) Refresh(ctx context.Context) error {
	_, err := s.update(ctx, nil)
	return err
}

func (s *Weather) update(parent context.Context, target *weatherTarget) (model.Weather, error) {
	ctx, cancel := context.WithTimeout(parent, s.Timeout)
	defer cancel()
	var empty model.Weather
	// 同地区同窗口的订阅直接复用缓存。等锁期间只重试取锁，不轮询天气键。
	if target != nil {
		current, err := s.read(ctx)
		if err != nil {
			return empty, err
		}
		slot := time.Now().Truncate(WeatherInterval)
		if target.matches(current) && current.Weather.CrawledAt.Truncate(WeatherInterval).Equal(slot) {
			return current.Weather, nil
		}
	}
	// 需要写入时共用一把锁。取锁后重新读取当前地区，避免定时任务按旧地址刷新。
	owner := pkg.ID()
	for {
		ok, err := s.Cache.Reserve(ctx, repository.WeatherLock, owner, s.Timeout+2*time.Second)
		if err != nil {
			return empty, pkg.WeatherUnavailable
		}
		if ok {
			break
		}
		select {
		case <-ctx.Done():
			return empty, pkg.WeatherUnavailable
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer func() {
		release, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer stop()
		if s.Cache.Remove(release, repository.WeatherLock, owner) != nil {
			pkg.Log(ctx).Warn("weather lock release failed")
		}
	}()
	current, err := s.read(ctx)
	if err != nil {
		return empty, err
	}
	code, hash := current.Weather.Adcode, current.AddressHash
	if target == nil {
		if code == "" {
			code = Beijing
		}
	} else if !target.matches(current) {
		code, hash = target.code, target.hash
		if code == "" {
			code, err = s.Source.Geocode(ctx, target.address)
			if err != nil {
				return empty, err
			}
		}
	}
	now := time.Now()
	slot := now.Truncate(WeatherInterval)
	if code == current.Weather.Adcode && current.Weather.CrawledAt.Truncate(WeatherInterval).Equal(slot) {
		return current.Weather, nil
	}
	// 回切地区或 Redis 发布失败后重试时，优先恢复当前窗口已入库的快照。绝不直接向前端返回数据库结果。
	w, err := s.Store.Weather(ctx, code, slot)
	if errors.Is(err, pkg.Missing) {
		w, err = s.Source.Weather(ctx, code, now)
		if err != nil {
			return empty, err
		}
		w.Slot = slot
		if err = s.Store.SaveWeather(ctx, &w); err != nil {
			return empty, err
		}
	} else if err != nil {
		return empty, err
	}
	raw, err := json.Marshal(snapshot{AddressHash: hash, Weather: w})
	if err != nil {
		return empty, err
	}
	if s.Cache.PublishWeather(ctx, owner, string(raw)) != nil {
		return empty, pkg.WeatherUnavailable
	}
	current, err = s.read(ctx)
	if err != nil || current.Weather.Adcode != code || !current.Weather.CrawledAt.Equal(w.CrawledAt) {
		return empty, pkg.WeatherUnavailable
	}
	return current.Weather, nil
}
