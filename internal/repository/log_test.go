package repository

import (
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
)

func TestQueueDisabled(t *testing.T) {
	q := Store{}.NewQueue(config.RequestLog{QueueSize: 10, WorkerCount: 2})
	q.Push(model.RequestLog{})
	q.Close()
	if q.input != nil || q.dropped.Load() != 0 {
		t.Fatal("disabled queue allocated or counted logs")
	}
}

func TestQueueDrainAndCleanup(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	if err = model.Migrate(db); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: db}
	// 设置较长的刷新周期，确保最后一个不足批次的请求依赖 Close 才能入库。
	q := store.NewQueue(config.RequestLog{
		Enabled:       true,
		QueueSize:     10,
		BatchSize:     2,
		WorkerCount:   2,
		FlushInterval: time.Hour,
	})
	for i := range 5 {
		q.Push(model.RequestLog{StatusCode: 200 + i})
	}
	q.Close()
	var count int64
	if err = db.Model(&model.RequestLog{}).Count(&count).Error; err != nil || count != 5 {
		t.Fatal(count, err)
	}
	if err = store.Cleanup(t.Context(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&model.RequestLog{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
