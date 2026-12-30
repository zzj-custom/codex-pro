package repository

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

type Queue struct {
	input    chan model.RequestLog
	workers  sync.WaitGroup
	dropped  atomic.Uint64
	lastWarn atomic.Int64
}

// NewQueue 为每个写入协程分配独立批次。达到条数或刷新间隔任一条件即写库，
// 收到通道关闭信号后提交最后一个批次，防止低流量时少量日志长期滞留。
func (s Store) NewQueue(c config.RequestLog) *Queue {
	// 禁用落库时保留相同的关闭路径，不分配通道或启动后台协程。
	if !c.Enabled {
		return &Queue{}
	}
	q := &Queue{input: make(chan model.RequestLog, c.QueueSize)}
	for range c.WorkerCount {
		q.workers.Go(func() {
			ticker := time.NewTicker(c.FlushInterval)
			defer ticker.Stop()
			batch := make([]model.RequestLog, 0, c.BatchSize)
			flush := func() {
				if len(batch) == 0 {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				err := pkg.Retry(ctx, 2, 100*time.Millisecond, func() error {
					return s.DB.WithContext(ctx).CreateInBatches(&batch, c.BatchSize).Error
				})
				if err != nil {
					slog.Error("request log batch failed", "size", len(batch))
				}
				clear(batch)
				batch = batch[:0]
			}
			for {
				select {
				case row, ok := <-q.input:
					if !ok {
						flush()
						return
					}
					batch = append(batch, row)
					if len(batch) >= c.BatchSize {
						flush()
					}
				case <-ticker.C:
					flush()
				}
			}
		})
	}
	return q
}

// Push 使用非阻塞投递。数据库持续变慢时优先保证 HTTP 可用性；用原子计数累计丢弃量，
// 并用 CAS 限制告警频率，避免不同请求同时输出大量重复警告。
func (q *Queue) Push(row model.RequestLog) {
	if q.input == nil {
		return
	}
	select {
	case q.input <- row:
	default:
		n := q.dropped.Add(1)
		prev, now := q.lastWarn.Load(), time.Now().Unix()
		if now-prev >= 10 && q.lastWarn.CompareAndSwap(prev, now) {
			slog.Warn("request log queue full", "total_dropped", n)
		}
	}
}

// Close 只能在所有 HTTP 请求结束后调用，避免仍在运行的请求向已关闭的通道发送数据。
func (q *Queue) Close() {
	if q.input != nil {
		close(q.input)
		q.workers.Wait()
	}
}
