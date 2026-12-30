package model

import (
	"time"

	"gorm.io/gorm"
)

// Base 由各业务表内嵌。GORM 自动维护创建和修改时间，API 仅按需暴露创建时间。
type Base struct {
	ID        uint64    `json:"id" gorm:"primaryKey"`
	CreatedAt time.Time `json:"created_at" gorm:"index"`
	UpdatedAt time.Time `json:"-"`
}

type User struct {
	Base
	Email       string `gorm:"size:128;uniqueIndex"`
	Nickname    string `gorm:"size:64"`
	Avatar      string `gorm:"size:512"`
	Status      int
	LastLoginAt time.Time
	LastLoginIP string `gorm:"size:64"`
	DeletedAt   gorm.DeletedAt
}

func (User) TableName() string { return "codex_user" }

const (
	// 验证码状态为数据库协议的一部分，依次为有效、已消费、已作废、已锁定。调整顺序需要同步迁移历史数据。
	Active = iota
	Used
	Invalid
	Locked
)

// EmailCode.Code 保存带服务端密钥的摘要，数据库和 Redis 均不保留邮件中的六位明文。
// ExpiredAt 是校验依据，清理作业延迟执行也不会延长验证码有效期。
type EmailCode struct {
	Base
	Email        string    `gorm:"size:128;index:idx_verification"`
	Scene        string    `gorm:"size:32;index:idx_verification"`
	Code         string    `gorm:"size:64"`
	ExpiredAt    time.Time `gorm:"index:idx_verification;index"`
	UsedAt       *time.Time
	AttemptCount int
	SendIP       string `gorm:"size:64"`
	Status       int    `gorm:"index:idx_verification"`
}

func (EmailCode) TableName() string { return "codex_email_code" }

// Session 只保存会话标识和有效期。退出登录时删除该记录，Redis 故障期间仍可撤销令牌。
type Session struct {
	Base
	JTI       string    `gorm:"size:64;uniqueIndex"`
	UserID    uint64    `gorm:"index"`
	ExpiresAt time.Time `gorm:"index"`
}

func (Session) TableName() string { return "codex_session" }

// Image 使用 Bing 的业务日期去重。LocalPath 相对于 storage.image_dir 保存，方便迁移数据卷。
// IsLiked 和 DownloadURL 只存在于当前响应，不能把一个用户的点赞状态写入图片公共记录。
type Image struct {
	Base
	BingDate       string    `json:"date" gorm:"type:char(8);uniqueIndex"`
	FullStartDate  string    `json:"-" gorm:"size:14"`
	Title          string    `json:"title" gorm:"size:255"`
	Copyright      string    `json:"copyright" gorm:"size:512"`
	CopyrightLink  string    `json:"copyright_link" gorm:"size:1024"`
	URLBase        string    `json:"-" gorm:"size:255;column:url_base"`
	UHDURL         string    `json:"uhd_url" gorm:"size:1024;column:uhd_url"`
	RemoteURL      string    `json:"-" gorm:"size:1024"`
	LocalPath      string    `json:"-" gorm:"size:512"`
	FileName       string    `json:"-" gorm:"size:128"`
	MimeType       string    `json:"-" gorm:"size:64"`
	FileSize       int64     `json:"file_size"`
	Width          int       `json:"width"`
	Height         int       `json:"height"`
	SHA256         string    `json:"-" gorm:"column:sha256;size:64"`
	ResolutionTag  string    `json:"resolution_tag" gorm:"size:16"`
	DownloadStatus int       `json:"download_status" gorm:"index"`
	DownloadRetry  int       `json:"-"`
	LikeCount      uint64    `json:"like_count"`
	DownloadCount  uint64    `json:"download_count"`
	RawJSON        string    `json:"-" gorm:"type:json"`
	CrawledAt      time.Time `json:"-"`
	IsLiked        bool      `json:"is_liked" gorm:"-"`
	DownloadURL    string    `json:"download_url" gorm:"-"`
}

func (Image) TableName() string { return "codex_image" }

// ImageLike 的联合唯一索引是幂等写入的最终保证。取消点赞使用物理删除，允许同一用户再次点赞。
type ImageLike struct {
	Base
	ImageID uint64 `gorm:"uniqueIndex:uk_image_user"`
	UserID  uint64 `gorm:"uniqueIndex:uk_image_user;index"`
}

func (ImageLike) TableName() string { return "codex_image_like" }

// DailyQuote 同时保存展示字段与上游原始 JSON。IsFallback 是请求产生的标志，不参与持久化。
type DailyQuote struct {
	Base         `json:"-"`
	QuoteDate    string    `json:"date" gorm:"type:char(8);uniqueIndex"`
	Content      string    `json:"content" gorm:"type:text"`
	Note         string    `json:"note" gorm:"type:text"`
	Translation  string    `json:"translation" gorm:"type:text"`
	Author       string    `json:"author" gorm:"size:255"`
	Caption      string    `json:"caption" gorm:"size:512"`
	Picture      string    `json:"picture" gorm:"size:1024"`
	Picture2     string    `json:"picture2" gorm:"size:1024"`
	TTS          string    `json:"tts" gorm:"size:1024"`
	LikeCountRaw string    `json:"-" gorm:"size:32"`
	Source       string    `json:"-" gorm:"size:64"`
	RawJSON      string    `json:"-" gorm:"type:json"`
	CrawledAt    time.Time `json:"-"`
	IsFallback   bool      `json:"is_fallback" gorm:"-"`
}

func (DailyQuote) TableName() string { return "codex_daily_quote" }

// RequestLog 只接收经过脱敏和长度限制的数据。Path 保留实际路径，RoutePattern 方便按路由聚合统计。
type RequestLog struct {
	Base
	RequestID    string `gorm:"size:64;index"`
	Method       string `gorm:"size:16"`
	Path         string `gorm:"size:512;index"`
	RoutePattern string `gorm:"size:255"`
	RawQuery     string `gorm:"size:1024"`
	StatusCode   int
	ClientIP     string `gorm:"size:64"`
	UserAgent    string `gorm:"size:512"`
	Referer      string `gorm:"size:1024"`
	UserID       uint64 `gorm:"index"`
	LatencyMS    int64  `gorm:"column:latency_ms"`
	RequestBody  string `gorm:"type:text"`
	ResponseBody string `gorm:"type:text"`
	ResponseSize int
	ErrorMsg     string `gorm:"type:text"`
}

func (RequestLog) TableName() string { return "codex_request_log" }

type JobRunLog struct {
	Base
	Name                  string `gorm:"size:32"`
	Trigger               string `gorm:"size:32"`
	StartedAt, FinishedAt time.Time
	ElapsedMS, FileSize   int64
	Status                string `gorm:"size:32"`
	ErrorMsg              string `gorm:"type:text"`
}

func (JobRunLog) TableName() string { return "codex_job_run_log" }

// Migrate 集中声明所有受管理的表。生产环境关闭自动迁移时应在发布前单独执行对应变更。
func Migrate(db *gorm.DB) error {
	return db.AutoMigrate(
		&User{}, &EmailCode{}, &Session{},
		&Image{}, &ImageLike{}, &DailyQuote{}, &Weather{},
		&RequestLog{}, &JobRunLog{},
	)
}
