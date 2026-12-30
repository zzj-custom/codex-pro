package infra

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"time"

	"codex-pro/internal/config"
	"codex-pro/internal/pkg"
)

type Mailer struct{ Config config.SMTP }

// Send 为每次发信建立独立连接，使用隐式 TLS 或强制 STARTTLS，握手成功后才发送认证信息。
// net/smtp 不接受 Context，借助连接截止时间和取消回调中断阻塞的网络读写。
func (m Mailer) Send(ctx context.Context, to, code string, ttl time.Duration) error {
	c := m.Config
	if c.Username == "" || c.Password == "" {
		return errors.New("SMTP credentials missing")
	}
	return pkg.Retry(ctx, c.RetryCount, time.Second, func() error {
		ctx, cancel := context.WithTimeout(ctx, c.Timeout)
		defer cancel()
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
		if err != nil {
			return err
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		deadline, _ := ctx.Deadline()
		if err = conn.SetDeadline(deadline); err != nil {
			return err
		}
		tc := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
		var wire net.Conn = conn
		if c.UseSSL {
			wire = tls.Client(conn, tc)
		}
		client, err := smtp.NewClient(wire, c.Host)
		if err != nil {
			return err
		}
		defer client.Close()
		if !c.UseSSL {
			if err = client.StartTLS(tc); err != nil {
				return err
			}
		}
		if err = client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return err
		}
		if err = client.Mail(c.Username); err != nil {
			return err
		}
		if err = client.Rcpt(to); err != nil {
			return err
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		from := (&mail.Address{Name: c.FromName, Address: c.Username}).String()
		const message = "From: %s\r\nTo: %s\r\nSubject: %s\r\n" +
			"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" +
			"您的登录验证码为 %s，有效期 %s。请勿转发。\r\n"
		subject := mime.QEncoding.Encode("UTF-8", "每日图集登录验证码")
		_, err = fmt.Fprintf(w, message, from, to, subject, code, ttl)
		if err != nil {
			return err
		}
		// 以服务器确认 DATA 结束作为成功边界。之后断开连接无需再次投递，以免用户收到重复邮件。
		return w.Close()
	})
}
