package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// OpenLog 先于配置解析启动，父进程和各代工作进程均以追加模式写同一份日志。
func OpenLog(service string) (*os.File, error) {
	dir := "build/logs"
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if filepath.Base(wd) == "build" {
		dir = "logs"
	}
	if err = os.MkdirAll(dir, 0750); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, service+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	slog.SetDefault(newLogger(service, f, os.Stderr))
	return f, nil
}

func newLogger(service string, file, terminal io.Writer) *slog.Logger {
	return slog.New(slog.NewMultiHandler(
		slog.NewJSONHandler(file, &slog.HandlerOptions{AddSource: true, Level: slog.LevelInfo}),
		slog.NewJSONHandler(terminal, &slog.HandlerOptions{AddSource: true, Level: slog.LevelWarn}),
	)).With("service", service, "pid", os.Getpid())
}

// Cause 只提取可安全记录的错误类别，避免 URL、认证信息及驱动回显的业务数据进入日志。
func Cause(err error) string {
	if err == nil {
		return ""
	}
	for _, target := range []error{context.DeadlineExceeded, context.Canceled, io.EOF, io.ErrUnexpectedEOF, io.ErrShortWrite, os.ErrNotExist, os.ErrPermission, os.ErrDeadlineExceeded} {
		if errors.Is(err, target) {
			return target.Error()
		}
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "DNS 解析失败"
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "网络超时"
	}
	return fmt.Sprintf("%T", err)
}

// Stack 只记录调用位置，不记录 panic 值或函数参数。
func Stack() string {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	var out strings.Builder
	for {
		frame, more := frames.Next()
		fmt.Fprintf(&out, "%s %s:%d\n", frame.Function, frame.File, frame.Line)
		if !more {
			return out.String()
		}
	}
}
