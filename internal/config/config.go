package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Load 依次合并同目录基础配置、指定环境配置和环境变量。发现未知字段立即报错，防止配置拼写错误被静默忽略。
func Load(path string) (Config, error) {
	var c Config
	base := filepath.Join(filepath.Dir(path), "config.toml")
	paths := []string{path}
	if filepath.Clean(path) != base {
		if _, err := os.Stat(base); err == nil {
			paths = []string{base, path}
		}
	}
	for _, file := range paths {
		meta, err := toml.DecodeFile(file, &c)
		if err != nil {
			return c, err
		}
		if keys := meta.Undecoded(); len(keys) > 0 {
			return c, fmt.Errorf("unknown TOML key %s", keys[0])
		}
	}
	if err := override(reflect.ValueOf(&c).Elem(), "APP"); err != nil {
		return c, err
	}
	return c, c.validate()
}

// override 递归读取结构体的 TOML 标签，映射到 APP_ 开头的环境变量。
// 先解析 TOML 再展开字符串，密码中的引号、反斜线等字符不会改写 TOML 结构。
// 环境变量中的数组用英文逗号分隔，时间值必须带单位，如 500ms、20s。
func override(v reflect.Value, prefix string) error {
	for i := 0; i < v.NumField(); i++ {
		field := v.Field(i)
		key := prefix + "_" + strings.ToUpper(v.Type().Field(i).Tag.Get("toml"))
		if field.Kind() == reflect.Struct {
			if err := override(field, key); err != nil {
				return err
			}
			continue
		}
		if key == "APP_AUTH_JWT_SECRET" {
			key = "APP_JWT_SECRET"
		}
		if field.Kind() == reflect.String {
			field.SetString(os.ExpandEnv(field.String()))
		}
		raw, ok := os.LookupEnv(key)
		if !ok {
			continue
		}
		switch {
		case field.Kind() == reflect.String:
			field.SetString(raw)
		case field.Kind() == reflect.Slice:
			field.Set(reflect.ValueOf(strings.FieldsFunc(raw, func(r rune) bool { return r == ',' })))
		case field.Type() == reflect.TypeOf(time.Duration(0)):
			d, err := time.ParseDuration(raw)
			if err != nil {
				return fmt.Errorf("invalid duration %s", key)
			}
			field.SetInt(int64(d))
		case field.Kind() == reflect.Bool:
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return fmt.Errorf("invalid boolean %s", key)
			}
			field.SetBool(b)
		default:
			n, err := strconv.ParseInt(raw, 10, field.Type().Bits())
			if err != nil {
				return fmt.Errorf("invalid integer %s", key)
			}
			field.SetInt(n)
		}
	}
	return nil
}

// validate 在启动监听前统一检查硬约束，避免非法计时器、零容量限流器和空密钥进入运行期。
// 分布式锁必须比任务超时长，否则上一次下载尚未结束，另一实例就可能获得同一把锁。
func (c Config) validate() error {
	if _, err := time.LoadLocation(c.App.Timezone); err != nil {
		return err
	}
	s, a, l, j := c.Server, c.Auth, c.RequestLog, c.Cron
	switch {
	case c.Weather != (Weather{}) && (strings.TrimSpace(c.Weather.AmapKey) != c.Weather.AmapKey ||
		c.Weather.Timeout < time.Second || c.Weather.Timeout >= time.Minute || c.Weather.RequestsPerHour < 1):
		return errors.New("invalid weather settings")
	case len(a.JWTSecret) < 32:
		return errors.New("APP_JWT_SECRET must contain at least 32 bytes")
	case c.MySQL.Database != "app" || c.MySQL.TablePrefix != "codex_":
		return errors.New("expected app.codex_ schema")
	case s.Port < 1 || s.Port > 65535 || s.RequestsPerSecond < 1 || s.MaxRequestBodyBytes < 1 ||
		s.ReadTimeout <= 0 || s.WriteTimeout <= 0 || s.IdleTimeout <= 0 || s.ShutdownTimeout <= 0:
		return errors.New("invalid server limits")
	case s.Mode != "release" && s.Mode != "test" && s.Mode != "debug":
		return errors.New("invalid server mode")
	case a.CodeLength != 6 || a.CodeTTL < time.Second || a.CodeResendInterval < time.Second ||
		a.AccessTokenTTL < time.Second ||
		a.SendPerHour < 1 || a.LoginPerHour < 1 || a.MaxVerifyAttempts < 1:
		return errors.New("invalid auth limits")
	case l.QueueSize < 1 || l.BatchSize < 1 || l.WorkerCount < 1 || l.FlushInterval <= 0 ||
		l.MaxBodyLength < 1 || l.MaxBodyLength > 65535 || l.RetentionDays < 1:
		return errors.New("invalid request log limits")
	case j.Timeout <= 0 || j.EnableLock && j.LockTTL <= j.Timeout:
		return errors.New("job timeout must be positive and shorter than lock TTL")
	case c.Storage.ImageDir == "" || c.Storage.MaxImageBytes <= 10240 ||
		c.Crawler.HTTPTimeout <= 0 || c.Crawler.RetryBackoff <= 0 ||
		c.Crawler.RetryCount < 0 || c.Crawler.RetryCount > 10 ||
		c.SMTP.Timeout <= 0 || c.SMTP.RetryCount < 0 || c.SMTP.RetryCount > 5:
		return errors.New("invalid storage or upstream settings")
	}
	return nil
}
