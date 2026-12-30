package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"codex-pro/internal/config"
)

// process 记录工作进程和唯一的 Wait 结果。容器 PID 1 始终由父进程持有。
type process struct {
	cmd  *exec.Cmd
	done chan error
}

// start 通过匿名管道等待新工作进程就绪。父进程必须关闭自己持有的写端，
// 否则子进程启动中途退出时读端收不到 EOF，父进程会一直等到超时。
func start(path string, listener *os.File) (*process, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	cmd := exec.Command(binary, "-config", path, "-worker")
	cmd.ExtraFiles = []*os.File{listener, write}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// 工作进程使用独立的进程组，避免终端 Ctrl+C 与父进程转发的 TERM 重复触发强制退出。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	write.Close()
	if err != nil {
		return nil, err
	}
	p := &process{cmd, make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	ready := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(read, make([]byte, 1))
		ready <- err
	}()
	select {
	case err = <-ready:
		if err == nil {
			return p, nil
		}
	case <-time.After(60 * time.Second):
		err = errors.New("worker readiness timeout")
	}
	cmd.Process.Kill()
	<-p.done
	return nil, fmt.Errorf("worker failed to start: %w", err)
}

// stop 先让工作进程按服务配置排空请求。额外的两秒用于关闭连接和写最后的日志，
// 超时后回收子进程，防止阻塞下次重载。
func (p *process) stop(timeout time.Duration) {
	p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(timeout + 2*time.Second):
		p.cmd.Process.Kill()
		<-p.done
	}
}

// supervise 在容器整个生命周期内持有同一个监听描述符。重载时新旧进程可同时接收连接，
// 只有新进程确认就绪后才通知旧进程退出。监听地址变化需要重新创建容器。
func supervise(path string, c config.Server) error {
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR2)
	defer signal.Stop(signals)
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	fd, err := ln.(*net.TCPListener).File()
	ln.Close()
	if err != nil {
		return err
	}
	defer fd.Close()
	active, err := start(path, fd)
	if err != nil {
		return err
	}
	for {
		select {
		case err = <-active.done:
			if err == nil {
				return errors.New("worker stopped unexpectedly")
			}
			return err
		case sig := <-signals:
			slog.Info("supervisor signal", "signal", sig.String())
			switch sig {
			case syscall.SIGHUP, syscall.SIGUSR2:
				cfg, e := config.Load(path)
				if e != nil || cfg.Server.Port != c.Port || cfg.Server.Host != c.Host {
					slog.Error("reload rejected: invalid configuration or listener address changed")
					continue
				}
				next, e := start(path, fd)
				if e != nil {
					slog.Error("reload failed, keeping current worker", "error", e)
					continue
				}
				active.stop(c.ShutdownTimeout)
				active, c = next, cfg.Server
			default:
				fd.Close()
				active.stop(c.ShutdownTimeout)
				return nil
			}
		}
	}
}
