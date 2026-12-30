package config

import (
	"strings"
	"testing"
	"time"
)

func TestProfilesAndOverrides(t *testing.T) {
	t.Setenv("APP_JWT_SECRET", strings.Repeat("k", 32))
	t.Setenv("APP_SERVER_PORT", "9876")
	t.Setenv("APP_MYSQL_PASSWORD", `'quoted"$test`)
	t.Setenv("APP_CRON_RUN_ON_STARTUP", "false")
	t.Setenv("APP_CRAWLER_HTTP_TIMEOUT", "8s")
	c, err := Load("../../configs/config.prod.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.MySQL.Addr != "mysql:3306" || c.MySQL.Password != `'quoted"$test` || c.Server.Port != 9876 ||
		c.App.Env != "prod" || c.Cron.RunOnStartup || c.Auth.CodeTTL != 5*time.Minute || c.Crawler.HTTPTimeout != 8*time.Second {
		t.Fatal("override precedence")
	}
}

func TestRejectMissingSecret(t *testing.T) {
	t.Setenv("APP_JWT_SECRET", "")
	if _, err := Load("../../configs/config.dev.toml"); err == nil {
		t.Fatal("missing secret accepted")
	}
}

func TestWeatherConfig(t *testing.T) {
	t.Setenv("APP_JWT_SECRET", strings.Repeat("s", 32))
	t.Setenv("APP_WEATHER_AMAP_KEY", "test")
	cfg, err := Load("../../configs/config.prod.toml")
	if err != nil || cfg.Weather.Timeout != 15*time.Second ||
		cfg.Weather.AmapKey != "test" || cfg.Weather.RequestsPerHour != 120 {
		t.Fatal("weather config", err)
	}
	t.Setenv("APP_WEATHER_TIMEOUT", "-1m")
	if _, err = Load("../../configs/config.toml"); err == nil {
		t.Fatal("invalid weather timeout")
	}
}
