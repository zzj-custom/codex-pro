package repository

import (
	"context"
	"time"

	"gorm.io/gorm/clause"

	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

func (s Store) Weather(ctx context.Context, code string, slot time.Time) (model.Weather, error) {
	var w model.Weather
	err := s.DB.WithContext(ctx).Where("adcode = ? AND slot = ?", code, slot).Take(&w).Error
	return w, result(err)
}

func (s Store) SaveWeather(ctx context.Context, w *model.Weather) error {
	// 跨进程重试以唯一键兜底，已提交的历史快照不再修改。
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(w).Error
}

const (
	WeatherChannel = "weather:updated"
	WeatherKey     = "weather:current"
	WeatherLock    = "lock:weather"
)

type WeatherCache interface {
	Cache
	PublishWeather(ctx context.Context, owner, data string) error
	WatchWeather(ctx context.Context, notify func())
}

// 地区和天气共享一个键。原子校验锁所有者再整体覆盖，防止超时的旧进程把地区切回去。
func (r Redis) PublishWeather(ctx context.Context, owner, data string) error {
	const script = `
		if redis.call("get", KEYS[1]) ~= ARGV[1] then
			return 0
		end
		redis.call("set", KEYS[2], ARGV[2])
		redis.call("publish", ARGV[3], "updated")
		return 1`
	keys := []string{r.Prefix + WeatherLock, r.Prefix + WeatherKey}
	n, err := r.Client.Eval(ctx, script, keys, owner, data, r.Prefix+WeatherChannel).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return pkg.WeatherUnavailable
	}
	return nil
}

// WatchWeather 每个进程共用一个订阅。订阅确认（含重连）与变更通知都触发回读，
// 补齐断线期间错过的更新。频道中只发信号，天气数据始终取自当前键。
func (r Redis) WatchWeather(ctx context.Context, notify func()) {
	sub := r.Client.Subscribe(ctx, r.Prefix+WeatherChannel)
	defer sub.Close()
	events := sub.ChannelWithSubscriptions()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-events:
			if !ok {
				return
			}
			notify()
		}
	}
}
