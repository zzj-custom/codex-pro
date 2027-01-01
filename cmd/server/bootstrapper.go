package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"google.golang.org/grpc"
	"pft.local/codex-pro/internal/application"
	"pft.local/codex-pro/internal/config"
	"pft.local/codex-pro/internal/handler"
	"pft.local/codex-pro/internal/platform"
	"pft.local/codex-pro/internal/router"
	"pft.local/codex-pro/internal/rpc"
)

// worker 持有本代网关进程使用的只读配置。
type worker struct{ cfg config.Config }

// serve 复用同一条 gRPC 连接装配路由、订阅和队列，在关闭连接前排空后台写入。
func (w worker) serve(parent context.Context, l net.Listener, ready func()) error {
	conn, e := rpc.NewConn(w.cfg.GRPC)
	if e != nil {
		slog.Error("初始化 gRPC 客户端失败", "tls", w.cfg.GRPC.TLS, "cause", platform.Cause(e))
		return errors.New("gRPC 客户端地址或本地证书配置无效")
	}
	defer func(conn *grpc.ClientConn) {
		if err := conn.Close(); err != nil {
			slog.Warn("关闭 gRPC 连接失败", "cause", platform.Cause(err))
			return
		}
	}(conn)
	client := rpc.New(conn, w.cfg.GRPC)
	queue := application.NewQueue(client, w.cfg.Queue)
	shutdown, stop := context.WithCancel(parent)
	defer stop()
	routes, e := router.New(handler.Handler{Config: w.cfg, Client: client, Queue: queue, Shutdown: shutdown})
	if e != nil {
		slog.Error("初始化路由或可信代理失败", "cause", platform.Cause(e))
		queue.Drain(parent)
		return e
	}
	err := w.listen(shutdown, stop, l, ready, routes)
	ctx, end := context.WithTimeout(context.Background(), w.cfg.Queue.DrainTimeout)
	defer end()
	queue.Drain(ctx)
	return err
}

// listen 在继承的端口提供 HTTP 服务，关停时取消订阅并等待升级连接退出。
func (w worker) listen(parent context.Context, stop context.CancelFunc, l net.Listener, ready func(), routes *router.Router) error {
	var e error
	var connections sync.WaitGroup
	cfg := w.cfg.Server
	server := http.Server{
		Handler:           routes,
		ConnState:         trackConnections(&connections),
		ReadHeaderTimeout: cfg.Header,
		ReadTimeout:       cfg.Read,
		WriteTimeout:      cfg.Write,
		IdleTimeout:       cfg.Idle,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	ready()
	select {
	case <-parent.Done():
		// 仅关闭本代的监听副本。Serve 返回后不会再登记新连接。
		l.Close()
		<-done
	case e = <-done:
		stop()
	}
	// 直接 Shutdown 会丢弃已接收但尚未读完首部的请求。先让这些连接完成本次响应。
	server.SetKeepAlivesEnabled(false)
	deadline := time.AfterFunc(cfg.Shutdown, func() { slog.Warn("HTTP 排空超时，关闭剩余连接"); server.Close() })
	connections.Wait()
	deadline.Stop()
	routes.Wait()
	return e
}

// trackConnections 从 Accept 开始计数，HTTP 关闭或升级时移交。升级后的连接由路由层等待。
func trackConnections(active *sync.WaitGroup) func(net.Conn, http.ConnState) {
	return func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			active.Add(1)
		case http.StateClosed, http.StateHijacked:
			active.Done()
		}
	}
}
