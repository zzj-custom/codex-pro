package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"codex-pro/internal/repository"
)

type eventCache struct {
	repository.WeatherCache
	events chan struct{}
	reads  int
	value  string
}

func (c *eventCache) WatchWeather(ctx context.Context, notify func()) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.events:
			notify()
		}
	}
}

func (c *eventCache) Get(context.Context, string) (string, error) {
	c.reads++
	return c.value, nil
}

func TestWeatherFeedEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cache := &eventCache{
			events: make(chan struct{}),
			value:  `{"weather":{"adcode":"110000","crawled_at":"2026-12-29T08:00:00+08:00"}}`,
		}
		feed := NewWeatherFeed(&Weather{Cache: cache})
		go feed.Run(ctx)
		updates, unsubscribe := feed.Subscribe()
		synctest.Wait()
		if first := <-updates; first.Adcode != "110000" {
			t.Fatal("subscription did not catch up")
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if cache.reads != 1 {
			t.Fatal("unexpected polling", cache.reads)
		}
		// 不推进模拟时钟，事件一到就应分发。连接读取较慢时只保留最后一次更新。
		for _, code := range []string{"310000", "440100"} {
			cache.value = `{"weather":{"adcode":"` + code + `","crawled_at":"2026-12-29T08:10:00+08:00"}}`
			cache.events <- struct{}{}
			synctest.Wait()
		}
		select {
		case latest := <-updates:
			if latest.Adcode != "440100" {
				t.Fatal(latest.Adcode)
			}
		default:
			t.Fatal("no immediate update")
		}
		unsubscribe()
		cache.events <- struct{}{}
		synctest.Wait()
		if cache.reads != 3 {
			t.Fatal("read without subscribers", cache.reads)
		}
	})
}
