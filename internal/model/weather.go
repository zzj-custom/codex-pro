package model

import "time"

// 同一份高德实况可能持续多个采集周期，按地区与十分钟窗口去重，保留每轮历史。
type Weather struct {
	Base          `json:"-"`
	Adcode        string     `json:"adcode" gorm:"type:char(6);not null;uniqueIndex:uk_weather_slot"`
	Slot          time.Time  `json:"-" gorm:"not null;uniqueIndex:uk_weather_slot"`
	Region        string     `json:"region" gorm:"size:64"`
	Province      string     `json:"province" gorm:"size:64"`
	Temperature   float64    `json:"temperature"`
	TempMax       float64    `json:"temp_max"`
	TempMin       float64    `json:"temp_min"`
	Condition     string     `json:"condition" gorm:"size:64"`
	WindDirection string     `json:"wind_direction" gorm:"size:32"`
	WindPower     string     `json:"wind_power" gorm:"size:32"`
	Humidity      *int       `json:"humidity"`
	ReportTime    time.Time  `json:"report_time"`
	ForecastTime  time.Time  `json:"forecast_time"`
	CrawledAt     time.Time  `json:"crawled_at"`
	Daily         []Forecast `json:"daily" gorm:"serializer:json;type:json"`
}

func (Weather) TableName() string { return "codex_weather" }

type Forecast struct {
	Date         string  `json:"date"`
	DayWeather   string  `json:"day_weather"`
	NightWeather string  `json:"night_weather"`
	TempMax      float64 `json:"temp_max"`
	TempMin      float64 `json:"temp_min"`
}
