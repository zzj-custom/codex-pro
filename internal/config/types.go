// Package config 定义本服务可接受的 TOML 字段、环境覆盖范围及启动校验。
package config

import (
	"errors"
	"os"
	"strings"
	"time"

	"pft.local/codex-pro/internal/platform"
)

// GRPC 只管理客户端传输与回执等待预算，服务端仍可设置更短的截止时间。
type GRPC struct {
	platform.Transport
	ConnectTimeout       time.Duration `toml:"connect_timeout"`
	MaxReconnectDelay    time.Duration `toml:"max_reconnect_delay"`
	MaxInFlight          int           `toml:"max_in_flight"`
	RequestTimeout       time.Duration `toml:"request_timeout"`
	EmailTimeout         time.Duration `toml:"email_timeout"`
	WeatherStatusTimeout time.Duration `toml:"weather_status_timeout"`
	WeatherSelectTimeout time.Duration `toml:"weather_select_timeout"`
	DownloadTimeout      time.Duration `toml:"download_timeout"`
	LogTimeout           time.Duration `toml:"log_timeout"`
}

type Queue struct {
	LogCapacity      int           `toml:"log_capacity"`
	DownloadCapacity int           `toml:"download_capacity"`
	LogBatchSize     int           `toml:"log_batch_size"`
	FlushInterval    time.Duration `toml:"flush_interval"`
	DrainTimeout     time.Duration `toml:"drain_timeout"`
}

// Config 按 HTTP 入口、内部调用和异步队列划分。
type Config struct {
	GRPC   GRPC
	Queue  Queue
	Server struct {
		Header       time.Duration `toml:"read_header_timeout"`
		Shutdown     time.Duration `toml:"shutdown_timeout"`
		Address      string
		Read         time.Duration `toml:"read_timeout"`
		Write        time.Duration `toml:"write_timeout"`
		Idle         time.Duration `toml:"idle_timeout"`
		Origins      []string      `toml:"allowed_origins"`
		Proxies      []string      `toml:"trusted_proxies"`
		DownloadAuth bool          `toml:"download_requires_login"`
		Rate         int
	}
}

// ApplyEnv 只覆盖显式提供的变量，保留 TOML 缺省值。错误中只显示键名。
func (c *Config) ApplyEnv() error {
	if address, ok := os.LookupEnv("APP_GRPC_ADDRESS"); ok {
		c.GRPC.Address = address
	}
	if origins, ok := os.LookupEnv("APP_ALLOWED_ORIGINS"); ok {
		c.Server.Origins = strings.FieldsFunc(origins, func(r rune) bool { return r == ',' || r == ' ' })
	}
	if v, ok := os.LookupEnv("APP_DOWNLOAD_REQUIRES_LOGIN"); ok {
		if v != "true" && v != "false" {
			return errors.New("APP_DOWNLOAD_REQUIRES_LOGIN 必须是布尔值")
		}
		c.Server.DownloadAuth = v == "true"
	}
	return nil
}

// Validate 在启动前检查跨层时间预算和 gRPC 日志批次上限。
func (c Config) Validate() error {
	s, g, q := c.Server, c.GRPC, c.Queue
	if s.Address == "" || s.Rate < 1 || min(s.Header, s.Read, s.Write, s.Idle, s.Shutdown) <= 0 {
		return errors.New("server 地址不能为空，限流和超时须为正数")
	}
	if g.Address == "" || g.MaxInFlight < 1 || min(g.ConnectTimeout, g.MaxReconnectDelay, g.RequestTimeout, g.EmailTimeout, g.WeatherSelectTimeout, g.WeatherStatusTimeout, g.DownloadTimeout, g.LogTimeout) <= 0 {
		return errors.New("grpc 地址不能为空，并发数与各项超时须为正数")
	}
	if s.Write <= max(g.DownloadTimeout, g.RequestTimeout, g.EmailTimeout, g.WeatherStatusTimeout) {
		return errors.New("server.write_timeout 必须大于 HTTP 对应的 gRPC 超时")
	}
	if q.LogCapacity < 1 || q.DownloadCapacity < 1 || q.LogBatchSize < 1 || q.LogBatchSize > 200 || min(q.FlushInterval, q.DrainTimeout) <= 0 {
		return errors.New("queue 容量和时间须为正数，log_batch_size 须在 1 到 200 之间")
	}
	return nil
}
