package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"codex-pro/internal/config"
	"codex-pro/internal/crawler"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
	"codex-pro/internal/service"
)

type Scheduler struct {
	Weather *service.Weather
	Config  config.Config
	Zone    *time.Location
	Client  crawler.Client
	Files   crawler.Files
	Store   repository.Store
	Cache   repository.Cache
	timer   *cron.Cron
	cancel  context.CancelFunc
	startup sync.WaitGroup
}

// Start 同时接受五段和带秒的六段表达式。先解析全部配置再启动定时器，避免只有部分任务注册成功。
// 启动补抓另起协程，不占用 HTTP 服务的启动时间。
func (s *Scheduler) Start() error {
	cfg := s.Config.Cron
	parser := cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	s.timer = cron.New(cron.WithLocation(s.Zone), cron.WithParser(parser))
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	for _, task := range []struct{ name, spec, trigger string }{
		{"weather", fmt.Sprintf("*/%d * * * *", int(service.WeatherInterval/time.Minute)), "cron"},
		{"bing", cfg.BingSpec, "cron"},
		{"quote", cfg.QuoteSpec, "cron"},
		{"cleanup", cfg.CleanupSpec, "cron"},
		{"quote", cfg.QuoteRetrySpec, "retry"},
	} {
		if task.name == "weather" && s.Weather == nil || task.trigger == "retry" && task.spec == "" {
			continue
		}
		schedule, err := parser.Parse(task.spec)
		if err != nil {
			cancel()
			return err
		}
		s.timer.Schedule(schedule, cron.FuncJob(func() { s.run(ctx, task.name, task.trigger) }))
		slog.Info("scheduled", "job", task.name, "spec", task.spec, "next", schedule.Next(time.Now().In(s.Zone)))
	}
	s.timer.Start()
	if cfg.RunOnStartup {
		for _, name := range []string{"weather", "bing", "quote"} {
			if name == "weather" && s.Weather == nil {
				continue
			}
			s.startup.Go(func() { s.run(ctx, name, "startup") })
		}
	}
	return nil
}

// Stop 取消运行中任务的网络请求并等待 cron 和启动补抓退出。数据库需保留到任务日志写完之后。
func (s *Scheduler) Stop() {
	s.cancel()
	<-s.timer.Stop().Done()
	s.startup.Wait()
	s.Client.HTTP.CloseIdleConnections()
}

// run 是任务的统一执行入口。超时、异常恢复、锁竞争和最终落库在这里处理，业务函数只负责采集。
// 即使任务被取消，也为执行记录保留单独的短超时，便于排查失败和重启。
func (s *Scheduler) run(parent context.Context, name, trigger string) {
	cfg := s.Config.Cron
	ctx, cancel := context.WithTimeout(parent, cfg.Timeout)
	defer cancel()
	started := time.Now()
	today := started.In(s.Zone).Format("20060102")
	log := slog.With("job", name, "trigger", trigger, "date", today)
	run := model.JobRunLog{Name: name, Trigger: trigger, StartedAt: started, Status: "success"}
	var err error
	defer func() {
		if recover() != nil {
			err = errors.New("job panic")
			log.Error("job panic", "stack", string(debug.Stack()))
		}
		run.FinishedAt = time.Now()
		run.ElapsedMS = run.FinishedAt.Sub(run.StartedAt).Milliseconds()
		if err != nil {
			run.Status = "failed"
			run.ErrorMsg = err.Error()
			log.Error("job failed", "error", err)
		}
		log.Info("job ended", "status", run.Status, "elapsed_ms", run.ElapsedMS)
		flush, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if e := s.Store.SaveRun(flush, &run); e != nil {
			log.Error("job log unavailable")
		}
	}()
	log.Info("job started")
	// 天气刷新与订阅切换共用短时锁，不能再持有按天的任务锁，否则异常退出后会漏掉多个窗口。
	if cfg.EnableLock && name != "weather" {
		// 锁以业务日期隔离。随机所有者标识与 Lua 比较删除配合，确保旧任务不能释放新实例获得的锁。
		key, owner := "lock:job:"+name+":"+today, pkg.ID()
		var ok bool
		ok, err = s.Cache.Reserve(ctx, key, owner, cfg.LockTTL)
		if err != nil {
			return
		}
		if !ok {
			run.Status = "skipped"
			return
		}
		defer func() {
			release, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			if e := s.Cache.Remove(release, key, owner); e != nil {
				log.Warn("lock release failed")
			}
		}()
	}
	switch name {
	case "weather":
		err = s.Weather.Refresh(ctx)
	case "bing":
		run.FileSize, err = s.bing(ctx, today, trigger == "startup")
	case "quote":
		err = s.quote(ctx, today, trigger != "cron")
	case "cleanup":
		err = s.Store.Cleanup(ctx, time.Now().AddDate(0, 0, -s.Config.RequestLog.RetentionDays))
	}
}

// bing 先写元数据，再从库中读取可能已存在的下载状态和文件路径。
// 启动补抓优先检查当天文件；常规采集刷新元数据，但复用哈希一致的文件。
func (s *Scheduler) bing(ctx context.Context, today string, missingOnly bool) (int64, error) {
	if missingOnly {
		existing, err := s.Store.ByDate(ctx, today)
		if err != nil && err != pkg.Missing {
			return 0, err
		}
		if s.Files.Valid(existing) {
			return existing.FileSize, nil
		}
	}
	meta, err := s.Client.Bing(ctx)
	if err != nil {
		return 0, err
	}
	if err = s.Store.SaveMetadata(ctx, &meta); err != nil {
		return 0, err
	}
	slog.Info("Bing metadata saved", "date", meta.BingDate, "title", meta.Title)
	im, err := s.Store.ByDate(ctx, meta.BingDate)
	if err != nil {
		return 0, err
	}
	if s.Files.Valid(im) {
		return im.FileSize, nil
	}
	err = s.Client.Download(ctx, s.Files, &im)
	if err != nil {
		im.DownloadStatus = 2
	}
	persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	return im.FileSize, errors.Join(err, s.Store.SaveFile(persist, &im))
}

// quote 将延迟重试作为独立调度项。当天已有数据就跳过重试，避免上游更新较晚时用昨天的内容覆盖今天。
func (s *Scheduler) quote(ctx context.Context, today string, missingOnly bool) error {
	if missingOnly {
		if _, err := s.Store.Quote(ctx, today, false); !errors.Is(err, pkg.Missing) {
			return err
		}
	}
	q, err := s.Client.Quote(ctx)
	if err != nil {
		return err
	}
	if q.QuoteDate != today {
		slog.Warn("quote date differs, retry scheduled", "received", q.QuoteDate, "today", today)
	}
	if err = s.Store.SaveQuote(ctx, &q); err != nil {
		return err
	}
	slog.Info("quote saved", "date", q.QuoteDate)
	return nil
}
