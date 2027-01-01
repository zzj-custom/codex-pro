package application

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"pft.local/codex-pro/api"
	"pft.local/codex-pro/internal/config"
	"pft.local/codex-pro/internal/platform"
)

// Queue 隔离下载计数和访问日志的生产与消费，拥有独立的排空生命周期。
type Queue struct {
	cfg                  config.Queue
	client               *Gateway
	entries              chan *api.RequestLog
	counts               chan *api.ImageId
	wg                   sync.WaitGroup
	dropped, nextWarning atomic.Int64
	ctx                  context.Context
	stop                 context.CancelFunc
}

// NewQueue 创建有界的日志和计数通道，分组消费以隔离两种写入的压力。
func NewQueue(client *Gateway, cfg config.Queue) *Queue {
	ctx, stop := context.WithCancel(context.Background())
	q := &Queue{
		client: client, cfg: cfg,
		entries: make(chan *api.RequestLog, cfg.LogCapacity),
		counts:  make(chan *api.ImageId, cfg.DownloadCapacity),
		ctx:     ctx,
		stop:    stop,
	}
	for range 2 {
		q.wg.Go(q.logs)
		q.wg.Go(q.downloads)
	}
	return q
}

// Count 非阻塞地登记一次完整交付，队列满时告警并放弃本次计数。
func (q *Queue) Count(id uint64) {
	select {
	case q.counts <- &api.ImageId{Id: id}:
	default:
		slog.Warn("下载计数队列已满", "image_id", id, "capacity", cap(q.counts))
	}
}

// Log 接收脱敏请求摘要，队列满时按时间窗口合并丢弃告警。
func (q *Queue) Log(entry *api.RequestLog) {
	select {
	case q.entries <- entry:
	default:
		q.dropped.Add(1)
		now := time.Now().Unix()
		if previous := q.nextWarning.Load(); now >= previous && q.nextWarning.CompareAndSwap(previous, now+10) {
			slog.Warn("访问日志队列已满", "dropped", q.dropped.Swap(0))
		}
	}
}

// downloads 每条计数仅调用一次服务，结果不确定时禁止重试以免多计。
func (q *Queue) downloads() {
	for item := range q.counts {
		if q.ctx.Err() != nil {
			return
		}
		id := platform.ID()
		result := <-q.client.RecordDownload(q.ctx, Caller{ID: id}, item)
		if result.Code != 0 {
			slog.Warn("下载计数未确认", "request_id", id, "image_id", item.Id, "code", result.Code)
		}
	}
}

// logs 按批量阈值或定时器触发写入，通道关闭时送出最后一批。
func (q *Queue) logs() {
	tick := time.NewTicker(q.cfg.FlushInterval)
	defer tick.Stop()
	var entries []*api.RequestLog
	for {
		select {
		case <-q.ctx.Done():
			return
		case entry, ok := <-q.entries:
			if !ok {
				q.flush(entries)
				return
			}
			entries = append(entries, entry)
			if len(entries) < q.cfg.LogBatchSize {
				continue
			}
		case <-tick.C:
		}
		q.flush(entries)
		// 发送后转移切片所有权，空闲周期不创建批次。
		entries = nil
	}
}

// Drain 关闭生产入口并等待消费者，超过关停预算则取消在途调用。
// 所有 HTTP 和升级连接退出后调用，避免生产者向已关闭队列写入。
func (q *Queue) Drain(ctx context.Context) {
	cancel := context.AfterFunc(ctx, q.stop)
	defer cancel()
	defer q.stop()
	close(q.counts)
	close(q.entries)
	q.wg.Wait()
}

// flush 核对服务确认的条数，写入失败只报告数量以免暴露请求内容。
func (q *Queue) flush(entries []*api.RequestLog) {
	if len(entries) == 0 {
		return
	}
	id := platform.ID()
	result := <-q.client.AppendRequestLogs(q.ctx, Caller{ID: id}, &api.LogBatch{Entries: entries})
	if result.Code != 0 || int(result.Value.GetAccepted()) != len(entries) {
		slog.Warn("日志批次未确认", "request_id", id, "code", result.Code, "count", len(entries), "accepted", result.Value.GetAccepted())
	}
}
