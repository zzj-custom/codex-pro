package infra

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	driver "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	"gopkg.in/natefinch/lumberjack.v2"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"codex-pro/internal/config"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

// Logger 用同一个 JSON 处理器写控制台和滚动文件。启动摘要按白名单选择字段，禁止直接序列化完整配置。
func Logger(c config.Config) (io.Closer, error) {
	cfg := c.Log
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, err
	}
	file := &lumberjack.Logger{
		Filename:   cfg.FilePath,
		MaxSize:    cfg.MaxSizeMB,
		MaxAge:     cfg.MaxAgeDays,
		MaxBackups: cfg.MaxBackups,
		Compress:   cfg.Compress,
	}
	var writer io.Writer = file
	if cfg.Stdout {
		writer = io.MultiWriter(os.Stdout, file)
	}
	handler := slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: level})
	slog.SetDefault(slog.New(handler).With("service", c.App.Name, "env", c.App.Env, "version", "1.0", "pid", os.Getpid()))
	slog.Info("configuration loaded", "port", c.Server.Port, "timezone", c.App.Timezone,
		"database", c.MySQL.Database, "secrets", "******")
	if c.SMTP.Username == "" || c.SMTP.Password == "" {
		slog.Warn("SMTP credentials missing, email delivery unavailable")
	}
	return file, nil
}

type sqlLogger struct {
	logger.Interface
	slow time.Duration
}

// ParamsFilter 让 GORM 只输出带占位符的 SQL 模板。即使慢查询发生在登录或日志批量写入时，
// 参数中的邮箱、验证码摘要和请求体也不会被再次写到日志文件。
func (l sqlLogger) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

func (l sqlLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	elapsed := time.Since(begin)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		sql, _ := fc()
		pkg.Log(ctx).Error("SQL failed", "type", fmt.Sprintf("%T", err), "sql", sql)
	} else if elapsed >= l.slow {
		sql, n := fc()
		pkg.Log(ctx).Warn("slow SQL", "duration", elapsed, "sql", sql, "rows", n)
	}
}

// Database 通过驱动配置生成 DSN，使用与业务一致的时间解析位置。
// 生产库可关闭 AutoMigrate，改由独立的发布流程负责建表。
func Database(c config.MySQL, loc *time.Location) (*gorm.DB, error) {
	d := driver.NewConfig()
	d.Net, d.Addr, d.User, d.Passwd, d.DBName = "tcp", c.Addr, c.User, c.Password, c.Database
	d.Loc, d.ParseTime = loc, true
	d.Timeout, d.ReadTimeout, d.WriteTimeout = 5*time.Second, 15*time.Second, 10*time.Second
	d.Params = map[string]string{"charset": "utf8mb4"}
	db, err := gorm.Open(mysql.Open(d.FormatDSN()), &gorm.Config{
		TranslateError: true,
		NamingStrategy: schema.NamingStrategy{TablePrefix: c.TablePrefix, SingularTable: true},
		Logger:         sqlLogger{logger.Discard, c.SlowQueryThreshold},
	})
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(c.MaxOpenConns)
	pool.SetMaxIdleConns(c.MaxIdleConns)
	pool.SetConnMaxLifetime(c.ConnMaxLifetime)
	if c.AutoMigrate {
		if err = model.Migrate(db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4")); err != nil {
			pool.Close()
			return nil, err
		}
	}
	slog.Info("MySQL ready")
	return db, nil
}

// Redis 在启动时探测连接。认证可由 MySQL 接管，启用分布式锁的任务则在取锁失败时停止本次执行。
func Redis(c config.Redis) *redis.Client {
	r := redis.NewClient(&redis.Options{
		Addr:                  c.Addr,
		Password:              c.Password,
		DB:                    c.DB,
		DialTimeout:           c.DialTimeout,
		ReadTimeout:           c.ReadTimeout,
		WriteTimeout:          c.WriteTimeout,
		PoolSize:              c.PoolSize,
		MaxRetries:            -1,
		ContextTimeoutEnabled: true,
	})
	if err := r.Ping(context.Background()).Err(); err != nil {
		slog.Warn("Redis offline, authentication will use MySQL")
	} else {
		slog.Info("Redis ready")
	}
	return r
}
