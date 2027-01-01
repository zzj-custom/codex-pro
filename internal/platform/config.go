// Package platform 提供配置覆盖、双向 TLS、请求标识与父子进程生命周期设施。
package platform

import (
	"cmp"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"time"
	_ "time/tzdata"

	"github.com/BurntSushi/toml"
)

var Zone, _ = time.LoadLocation("Asia/Shanghai")
var RequestID = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

// ID 生成十六字节随机标识，用十六进制传输以满足元数据的字符限制。
func ID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Load 按基础、环境、开发私有配置和环境变量的顺序覆盖，遇到未声明的键立即失败。
func Load(dst interface{ ApplyEnv() error }) error {
	// 进程启动时只定位一次工作目录。IDE 从 build 启动时，配置与证书也应使用本项目的根目录。
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	if filepath.Base(wd) == "build" {
		if err := os.Chdir(filepath.Dir(wd)); err != nil {
			return err
		}
	}
	env := cmp.Or(os.Getenv("APP_ENV"), "dev")
	if env != "dev" && env != "prod" {
		return errors.New("APP_ENV 须为 dev 或 prod")
	}
	files := []string{"config", "config." + env}
	if env == "dev" {
		files = append(files, "config.local")
	}
	for _, name := range files {
		meta, e := toml.DecodeFile("configs/"+name+".toml", dst)
		if name == "config.local" && errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || len(meta.Undecoded()) > 0 {
			return fmt.Errorf("%s.toml 配置无效", name)
		}
	}
	return dst.ApplyEnv()
}

// Transport 描述内部调用地址及本服务独立的证书目录。
type Transport struct {
	Address string
	TLS     bool
	Dir     string
}

// Config 检查监听或拨号地址并加载本服务的双向 TLS 身份，明文只允许开发回环地址。
func (t Transport) Config() (*tls.Config, error) {
	host, _, e := net.SplitHostPort(t.Address)
	if e != nil {
		return nil, e
	}
	if !t.TLS {
		if os.Getenv("APP_ENV") == "prod" || !net.ParseIP(host).IsLoopback() {
			return nil, errors.New("仅本机开发允许关闭 mTLS")
		}
		return nil, nil
	}
	role := "codex-pro"
	pair, e := tls.LoadX509KeyPair(t.Dir+"/"+role+".crt", t.Dir+"/"+role+".key")
	if e != nil {
		return nil, e
	}
	pem, e := os.ReadFile(t.Dir + "/ca.crt")
	pool := x509.NewCertPool()
	if e != nil || !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("CA 无效")
	}
	c := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13}
	c.RootCAs = pool
	c.ServerName = "codex-base"
	return c, nil
}
