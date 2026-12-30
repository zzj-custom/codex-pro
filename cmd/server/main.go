package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"codex-pro/internal/config"
	"codex-pro/internal/crawler"
	"codex-pro/internal/handler"
	"codex-pro/internal/infra"
	"codex-pro/internal/job"
	"codex-pro/internal/repository"
	"codex-pro/internal/router"
	"codex-pro/internal/service"
)

func main() {
	path := flag.String("config", "../configs/config.toml", "TOML profile")
	worker := flag.Bool("worker", false, "serve inherited socket")
	flag.Parse()
	if err := run(*path, *worker); err != nil {
		slog.Error("service stopped", "error", err)
		os.Exit(1)
	}
}

// run 有两个入口。父进程只负责信号和端口，工作进程独立初始化数据库、缓存和任务。
// 这样重载配置时，新进程初始化失败不会影响当前服务，也不需要在多个进程间共享连接池。
func run(path string, worker bool) error {
	c, err := config.Load(path)
	if err != nil {
		return err
	}
	zone, _ := time.LoadLocation(c.App.Timezone)
	time.Local = zone
	if !worker {
		slog.SetDefault(
			slog.New(slog.NewJSONHandler(os.Stdout, nil)).
				With("service", c.App.Name, "env", c.App.Env, "version", "1.0", "pid", os.Getpid()))
		return supervise(path, c.Server)
	}

	logs, err := infra.Logger(c)
	if err != nil {
		return err
	}
	defer func() {
		slog.Info("日志关闭")
		logs.Close()
	}()

	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)

	if err = os.MkdirAll(c.Storage.ImageDir, 0755); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.Storage.ImageDir)
	if err != nil {
		return err
	}
	defer closeResource("image directory", root)

	db, err := infra.Database(c.MySQL, zone)
	if err != nil {
		return fmt.Errorf("MySQL initialization: %w", err)
	}
	pool, _ := db.DB()
	// 资源按创建顺序逆序释放。成功排空和中途启动失败共用这条关闭路径。
	defer closeResource("MySQL", pool)

	redis := infra.Redis(c.Redis)
	defer closeResource("Redis", redis)
	cache := repository.Redis{
		Client: redis,
		Prefix: c.Redis.KeyPrefix,
	}
	store := repository.Store{DB: db}
	content := &service.Content{Store: store, Root: root, Zone: zone}
	api := handler.API{
		Content: content,
		Auth: service.Auth{
			Config: c.Auth,
			Store:  store,
			Cache:  cache,
			Mail:   infra.Mailer{Config: c.SMTP},
		},
	}
	jobs := job.Scheduler{
		Config: c,
		Zone:   zone,
		Client: crawler.New(c.Crawler),
		Files: crawler.Files{
			Root:     root,
			MaxBytes: c.Storage.MaxImageBytes,
		},
		Store: store,
		Cache: cache,
	}

	// 所有连接共享同一数据源和推送循环。缺少凭据时只停用天气，其他路由正常服务。
	streamCtx, stopStreams := context.WithCancel(context.Background())
	defer stopStreams()
	var streams sync.WaitGroup
	if c.Weather.AmapKey != "" {
		jobs.Weather = &service.Weather{
			Store:   store,
			Cache:   cache,
			Source:  crawler.Amap{Client: jobs.Client, Key: c.Weather.AmapKey},
			Timeout: c.Weather.Timeout,
		}
		feed := service.NewWeatherFeed(jobs.Weather)
		api.Weather = &handler.WeatherStream{Context: streamCtx, Feed: feed, Origins: c.Server.AllowedOrigins}
	} else {
		slog.Warn("weather disabled, missing APP_WEATHER_AMAP_KEY")
	}

	// 与 supervisor.start 的 ExtraFiles 顺序保持一致。FD 3 是监听套接字，FD 4 是就绪通知管道。
	// FileListener 会复制描述符，转换完成后即可关闭原始文件，避免重载次数增加时泄漏句柄。
	socket := os.NewFile(3, "listener")
	listener, err := net.FileListener(socket)
	socket.Close()
	if err != nil {
		return err
	}
	defer listener.Close()
	queue := store.NewQueue(c.RequestLog)
	engine, err := router.New(c, api, queue)
	if err != nil {
		queue.Close()
		return err
	}
	if err = jobs.Start(); err != nil {
		queue.Close()
		return err
	}
	if api.Weather != nil {
		streams.Go(func() { api.Weather.Feed.Run(streamCtx) })
	}
	cfg := c.Server
	server := http.Server{
		// Shutdown 不等待已升级的 WebSocket，须覆盖整个 Gin 链，保证最终请求日志先于队列关闭。
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Upgrade") != "" {
				streams.Add(1)
				defer streams.Done()
			}
			engine.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(listener)
	}()
	// 只有路由、定时器和 HTTP 服务均已初始化后才向父进程确认就绪。
	// 如果父进程在初始化期间已经退出，管道写入失败，当前进程也必须退出。
	ready := os.NewFile(4, "ready")
	_, err = ready.Write([]byte{1})
	ready.Close()
	if err == nil {
		slog.Info("HTTP ready", "address", listener.Addr().String())
		select {
		case sig := <-signals:
			slog.Info("shutdown requested", "signal", sig.String())
		case err = <-done:
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	// 所有收尾步骤共享同一个超时预算，避免每一层等待完整的 shutdown_timeout。
	// 先取消爬虫，再等待存量 HTTP 请求结束。此后不会产生新计数和日志，才可以安全关闭队列。
	drained := make(chan struct{})
	go func() {
		stopStreams()
		jobs.Stop()
		slog.Info("cron stopped, draining HTTP")
		if e := server.Shutdown(ctx); e != nil {
			return
		}
		streams.Wait()
		content.Wait()
		queue.Close()
		slog.Info("request log queue drained")
		close(drained)
	}()
	select {
	case <-drained:
		slog.Info("HTTP and background work drained")
		return err
	case <-ctx.Done():
	case <-signals:
	}
	server.Close()
	return errors.New("forced shutdown")
}

func closeResource(name string, resource io.Closer) {
	if err := resource.Close(); err != nil {
		slog.Error("close failed", "resource", name, "error", err)
		return
	}
	slog.Info("closed", "resource", name)
}
