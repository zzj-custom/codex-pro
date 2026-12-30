package service

import (
	"context"
	"sync"
	"time"

	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

// WeatherFeed 每个进程共用一个 Redis 订阅和一个分发循环，连接数量不影响上游采集频率。
type WeatherFeed struct {
	Weather   *Weather
	changed   chan struct{}
	mu        sync.Mutex
	listeners map[chan model.Weather]struct{}
}

func NewWeatherFeed(weather *Weather) *WeatherFeed {
	return &WeatherFeed{
		Weather:   weather,
		changed:   make(chan struct{}, 1),
		listeners: make(map[chan model.Weather]struct{}),
	}
}

// 短时间内连续切换时只须回读一次最新值，不能让慢连接阻塞 Redis 订阅。
func (f *WeatherFeed) notify() {
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

func (f *WeatherFeed) Subscribe() (<-chan model.Weather, func()) {
	ch := make(chan model.Weather, 1)
	f.mu.Lock()
	f.listeners[ch] = struct{}{}
	f.mu.Unlock()
	// 在首帧读取与注册之间可能已发生下一次更新。注册后重新同步，首帧重复由连接端去重。
	f.notify()
	return ch, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.listeners, ch)
	}
}

func (f *WeatherFeed) Run(ctx context.Context) {
	var watch sync.WaitGroup
	watch.Go(func() { f.Weather.Cache.WatchWeather(ctx, f.notify) })
	defer watch.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.changed:
			// 通知先于回读到达。短暂的网络故障不能让已发布的天气等到下个采集窗口才送达。
			err := pkg.Retry(ctx, 3, 250*time.Millisecond, func() error { return f.broadcast(ctx) })
			if err != nil && ctx.Err() == nil {
				pkg.Log(ctx).Warn("weather snapshot unavailable after notification")
			}
		}
	}
}

func (f *WeatherFeed) broadcast(parent context.Context) error {
	f.mu.Lock()
	// 只分发给回读开始前已注册的连接，防止新连接先收到新地区又被旧地区覆盖。
	targets := make([]chan model.Weather, 0, len(f.listeners))
	for ch := range f.listeners {
		targets = append(targets, ch)
	}
	f.mu.Unlock()
	if len(targets) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	current, err := f.Weather.read(ctx)
	if err != nil || current.Weather.Adcode == "" {
		return err
	}
	for _, ch := range targets {
		// 分发循环是唯一写入者。每条连接只保留最新一条待推送消息。
		select {
		case <-ch:
		default:
		}
		ch <- current.Weather
	}
	return nil
}
