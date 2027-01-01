package domain

import (
	"time"
)

// Transfer 跟踪一次下载尚未成功写出的声明字节数。
type Transfer struct{ Remaining int64 }

// Accept 校验单块大小和剩余长度，只有合法块才能扣减未交付字节。
func (t *Transfer) Accept(size int) bool {
	if size <= 0 || size > 64<<10 || int64(size) > t.Remaining {
		return false
	}
	t.Remaining -= int64(size)
	return true
}

// Complete 判断声明的正文长度是否已经交付，调用方还需确认流正常结束。
func (t Transfer) Complete() bool { return t.Remaining == 0 }

// WeatherCursor 保存单个订阅者最近发出的地区和采集时刻。
type WeatherCursor struct {
	region    string
	collected time.Time
}

// Changed 按行政区编码与采集时间识别新帧，去掉重连时重复的快照。
func (c *WeatherCursor) Changed(region string, at time.Time) bool {
	if c.region == region && c.collected.Equal(at) {
		return false
	}
	c.region = region
	c.collected = at
	return true
}
