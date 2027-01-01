package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"time"

	"pft.local/codex-pro/internal/router"
)

// healthy 通过回环请求确认工作进程能响应。父进程一直持有监听端口，仅拨通 TCP 无法判断就绪。
func healthy(ctx context.Context, address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	switch host {
	case "", "0.0.0.0", "localhost":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if !net.ParseIP(host).IsLoopback() {
		return false
	}
	target := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: router.HealthPath}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return false
	}
	// 在 Compose 的 5 秒预算内退出，禁止跟随重定向误判为本机服务正常。
	client := http.Client{
		Timeout:       4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}
