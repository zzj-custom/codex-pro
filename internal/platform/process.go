package platform

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// Worker 在父进程传入的监听器上提供服务，初始化成功后通知就绪。
type Worker func(context.Context, net.Listener, func()) error

// child 保存工作进程与唯一退出结果，供换代或关闭时等待。
type child struct {
	cmd  *exec.Cmd
	done chan error
}

// Run 区分监听端口的父进程与继承描述符的工作进程，避免重复绑定。
// 父进程始终保留监听文件。新工作进程完成依赖检查后才退休旧进程。
func Run(address string, work Worker) error {
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		return serveChild(work)
	}
	return supervise(address)
}

// serveChild 恢复父进程传来的监听器，向业务入口提供退出上下文和就绪通知。
func serveChild(work Worker) error {
	fd := os.NewFile(3, "socket")
	l, e := net.FileListener(fd)
	fd.Close()
	if e != nil {
		return e
	}
	defer l.Close()
	ready := os.NewFile(4, "ready")
	defer ready.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return work(ctx, l, func() { ready.Write([]byte{1}); ready.Close() })
}

// supervise 打开监听套接字并保留描述符，供多代工作进程复用。
func supervise(address string) error {
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR2, os.Interrupt)
	defer signal.Stop(sig)
	l, e := net.Listen("tcp", address)
	if e != nil {
		slog.Error("绑定监听端口失败", "cause", Cause(e))
		return e
	}
	defer l.Close()
	file, e := l.(*net.TCPListener).File()
	if e != nil {
		return e
	}
	defer file.Close()
	return manage(file, sig)
}

// manage 串行处理换代与退出信号，候选进程未就绪时保留当前进程。
func manage(file *os.File, sig <-chan os.Signal) error {
	current, e := launch(file)
	if e != nil {
		return e
	}
	for {
		select {
		case e := <-current.done:
			return e
		case s := <-sig:
			if s == syscall.SIGTERM || s == os.Interrupt {
				return current.stop()
			}
			next, e := launch(file)
			if e != nil {
				slog.Error("换代失败，保留原工作进程", "cause", Cause(e))
				continue
			}
			if err := current.stop(); err != nil {
				slog.Warn("旧进程排空失败", "cause", Cause(err))
			}
			current = next
		}
	}
}

// launch 传递监听和就绪管道，等待新进程完成依赖检查，超时回收候选进程。
func launch(file *os.File) (*child, error) {
	r, w, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer r.Close()
	defer w.Close()
	path, e := os.Executable()
	if e != nil {
		return nil, e
	}
	c := &child{exec.Command(path, "worker"), make(chan error, 1)}
	c.cmd.ExtraFiles = []*os.File{file, w}
	c.cmd.Stdout = os.Stdout
	c.cmd.Stderr = os.Stderr
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if e = c.cmd.Start(); e != nil {
		return nil, e
	}
	w.Close()
	go func() { c.done <- c.cmd.Wait() }()
	r.SetReadDeadline(time.Now().Add(45 * time.Second))
	if _, e = r.Read(make([]byte, 1)); e != nil {
		c.stop()
		slog.Error("等待工作进程就绪失败", "worker_pid", c.cmd.Process.Pid, "cause", Cause(e))
		return nil, errors.New("工作进程未就绪")
	}
	slog.Info("工作进程已就绪", "worker_pid", c.cmd.Process.Pid)
	return c, nil
}

// stop 发送终止信号并等待排空，超过保护期限才强制回收子进程。
func (c *child) stop() error {
	c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-c.done:
		return err
	case <-time.After(80 * time.Second):
		slog.Error("工作进程排空超过 80 秒，强制退出", "worker_pid", c.cmd.Process.Pid)
		c.cmd.Process.Kill()
		return <-c.done
	}
}
