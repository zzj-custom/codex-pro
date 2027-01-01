// Package main 装配当前服务的依赖，管理端口继承、就绪信号和有序退出。
package main

import (
	"context"
	"log/slog"
	"os"

	"pft.local/codex-pro/internal/config"
	"pft.local/codex-pro/internal/platform"
)

// main 加载并校验本服务配置，交由父进程管理监听端口与工作进程。
func main() {
	os.Exit(run())
}

func run() int {
	file, err := platform.OpenLog("codex-pro")
	if err != nil {
		slog.Error("打开 build/logs 日志失败", "cause", platform.Cause(err))
		return 1
	}
	defer file.Close()
	var cfg config.Config
	if e := platform.Load(&cfg); e != nil {
		slog.Error("加载配置失败", "cause", e)
		return 1
	}
	if e := cfg.Validate(); e != nil {
		slog.Error("配置校验失败", "cause", e)
		return 1
	}
	if len(os.Args) > 1 && os.Args[1] == "health" {
		if !healthy(context.Background(), cfg.Server.Address) {
			slog.Warn("本机健康检查失败")
			return 1
		}
		return 0
	}
	if e := platform.Run(cfg.Server.Address, worker{cfg}.serve); e != nil {
		slog.Error("服务运行失败", "cause", platform.Cause(e))
		return 1
	}
	slog.Info("服务已停止")
	return 0
}
