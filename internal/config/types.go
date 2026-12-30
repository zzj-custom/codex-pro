package config

import "time"

type Config struct {
	App        App        `toml:"app"`
	Server     Server     `toml:"server"`
	MySQL      MySQL      `toml:"mysql"`
	Redis      Redis      `toml:"redis"`
	Log        Log        `toml:"log"`
	RequestLog RequestLog `toml:"request_log"`
	Auth       Auth       `toml:"auth"`
	SMTP       SMTP       `toml:"smtp"`
	Storage    Storage    `toml:"storage"`
	Crawler    Crawler    `toml:"crawler"`
	Weather    Weather    `toml:"weather"`
	Cron       Cron       `toml:"cron"`
}

type App struct {
	Name     string `toml:"name"`
	Env      string `toml:"env"`
	Timezone string `toml:"timezone"`
}

type Server struct {
	Host                  string        `toml:"host"`
	Port                  int           `toml:"port"`
	Mode                  string        `toml:"mode"`
	ReadTimeout           time.Duration `toml:"read_timeout"`
	WriteTimeout          time.Duration `toml:"write_timeout"`
	IdleTimeout           time.Duration `toml:"idle_timeout"`
	ShutdownTimeout       time.Duration `toml:"shutdown_timeout"`
	MaxRequestBodyBytes   int64         `toml:"max_request_body_bytes"`
	TrustedProxies        []string      `toml:"trusted_proxies"`
	AllowedOrigins        []string      `toml:"allowed_origins"`
	RequestsPerSecond     int           `toml:"requests_per_second"`
	DownloadRequiresLogin bool          `toml:"download_requires_login"`
}

type MySQL struct {
	Addr               string        `toml:"addr"`
	User               string        `toml:"user"`
	Password           string        `toml:"password"`
	Database           string        `toml:"database"`
	TablePrefix        string        `toml:"table_prefix"`
	MaxOpenConns       int           `toml:"max_open_conns"`
	MaxIdleConns       int           `toml:"max_idle_conns"`
	ConnMaxLifetime    time.Duration `toml:"conn_max_lifetime"`
	SlowQueryThreshold time.Duration `toml:"slow_query_threshold"`
	AutoMigrate        bool          `toml:"auto_migrate"`
}

type Redis struct {
	Addr         string        `toml:"addr"`
	Password     string        `toml:"password"`
	DB           int           `toml:"db"`
	DialTimeout  time.Duration `toml:"dial_timeout"`
	ReadTimeout  time.Duration `toml:"read_timeout"`
	WriteTimeout time.Duration `toml:"write_timeout"`
	PoolSize     int           `toml:"pool_size"`
	KeyPrefix    string        `toml:"key_prefix"`
}

type Log struct {
	Level                string        `toml:"level"`
	Stdout               bool          `toml:"stdout"`
	FilePath             string        `toml:"file_path"`
	MaxSizeMB            int           `toml:"max_size_mb"`
	MaxBackups           int           `toml:"max_backups"`
	MaxAgeDays           int           `toml:"max_age_days"`
	Compress             bool          `toml:"compress"`
	SlowRequestThreshold time.Duration `toml:"slow_request_threshold"`
}

type RequestLog struct {
	Enabled            bool          `toml:"enabled"`
	QueueSize          int           `toml:"queue_size"`
	BatchSize          int           `toml:"batch_size"`
	FlushInterval      time.Duration `toml:"flush_interval"`
	WorkerCount        int           `toml:"worker_count"`
	RecordResponseBody bool          `toml:"record_response_body"`
	MaxBodyLength      int           `toml:"max_body_length"`
	RetentionDays      int           `toml:"retention_days"`
}

type Auth struct {
	CodeLength         int           `toml:"code_length"`
	CodeTTL            time.Duration `toml:"code_ttl"`
	CodeResendInterval time.Duration `toml:"code_resend_interval"`
	MaxVerifyAttempts  int           `toml:"max_verify_attempts"`
	SendPerHour        int           `toml:"send_per_hour"`
	LoginPerHour       int           `toml:"login_per_hour"`
	JWTSecret          string        `toml:"jwt_secret"`
	JWTIssuer          string        `toml:"jwt_issuer"`
	AccessTokenTTL     time.Duration `toml:"access_token_ttl"`
}

type SMTP struct {
	Host       string        `toml:"host"`
	Port       int           `toml:"port"`
	Username   string        `toml:"username"`
	Password   string        `toml:"password"`
	FromName   string        `toml:"from_name"`
	UseSSL     bool          `toml:"use_ssl"`
	Timeout    time.Duration `toml:"timeout"`
	RetryCount int           `toml:"retry_count"`
}

type Storage struct {
	ImageDir      string `toml:"image_dir"`
	MaxImageBytes int64  `toml:"max_image_bytes"`
}

type Crawler struct {
	HTTPTimeout  time.Duration `toml:"http_timeout"`
	RetryCount   int           `toml:"retry_count"`
	RetryBackoff time.Duration `toml:"retry_backoff"`
	UserAgent    string        `toml:"user_agent"`
	Bing         Bing          `toml:"bing"`
	Iciba        Iciba         `toml:"iciba"`
}

type Bing struct {
	APIURL string `toml:"api_url"`
	Mkt    string `toml:"mkt"`
	Idx    int    `toml:"idx"`
}

type Iciba struct {
	APIURL string `toml:"api_url"`
}

type Weather struct {
	AmapKey         string        `toml:"amap_key"`
	Timeout         time.Duration `toml:"timeout"`
	RequestsPerHour int           `toml:"requests_per_hour"`
}

type Cron struct {
	BingSpec       string        `toml:"bing_spec"`
	QuoteSpec      string        `toml:"quote_spec"`
	QuoteRetrySpec string        `toml:"quote_retry_spec"`
	CleanupSpec    string        `toml:"cleanup_spec"`
	EnableLock     bool          `toml:"enable_lock"`
	LockTTL        time.Duration `toml:"lock_ttl"`
	Timeout        time.Duration `toml:"timeout"`
	RunOnStartup   bool          `toml:"run_on_startup"`
}
