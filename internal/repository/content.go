package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"codex-pro/internal/model"
)

type Filter struct {
	Page, Size          int
	Start, End, Keyword string
	Downloaded          bool
}

// Images 将筛选条件同时用于总数和当前页，按固定字段排序，用户输入只作为参数绑定。
// 原始抓取报文可能较大，列表和详情查询均不读取该字段。
func (s Store) Images(ctx context.Context, f Filter) ([]model.Image, int64, error) {
	q := s.DB.WithContext(ctx).Model(&model.Image{}).Omit("raw_json")
	if f.Start != "" {
		q = q.Where("bing_date >= ?", f.Start)
	}
	if f.End != "" {
		q = q.Where("bing_date <= ?", f.End)
	}
	if f.Keyword != "" {
		like := "%" + f.Keyword + "%"
		q = q.Where("(title LIKE ? OR copyright LIKE ?)", like, like)
	}
	if f.Downloaded {
		q = q.Where("download_status = ?", 1)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	offset := (f.Page - 1) * f.Size
	// 已知当前页为空时跳过明细查询，仍按接口约定返回 []。
	if int64(offset) >= total {
		return []model.Image{}, total, nil
	}
	var items []model.Image
	err := q.Order("bing_date DESC").Offset(offset).Limit(f.Size).Find(&items).Error
	return items, total, err
}

func (s Store) Image(ctx context.Context, id uint64) (model.Image, error) {
	var im model.Image
	err := s.DB.WithContext(ctx).Omit("raw_json").First(&im, id).Error
	return im, result(err)
}

// Liked 一次读取当前页面涉及的全部点赞关系，避免每张图片分别查询一次数据库。
func (s Store) Liked(ctx context.Context, uid uint64, items []model.Image) (map[uint64]bool, error) {
	if uid == 0 || len(items) == 0 {
		return nil, nil
	}
	ids := make([]uint64, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	var found []uint64
	err := s.DB.WithContext(ctx).Model(&model.ImageLike{}).
		Where("user_id = ? AND image_id IN ?", uid, ids).
		Pluck("image_id", &found).Error
	if err != nil || len(found) == 0 {
		return nil, err
	}
	liked := make(map[uint64]bool, len(found))
	for _, id := range found {
		liked[id] = true
	}
	return liked, nil
}

// SetLike 先锁图片再变更点赞关系，保证并发请求按同一顺序获取锁。
// 联合唯一索引阻止重复点赞，只有关系行确实变化时才修改冗余计数，计数最低为零。
func (s Store) SetLike(ctx context.Context, uid, id uint64, like bool) (uint64, error) {
	var im model.Image
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "like_count").First(&im, id).Error
		if err != nil {
			return err
		}
		link := model.ImageLike{UserID: uid, ImageID: id}
		var changed *gorm.DB
		if like {
			changed = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link)
		} else {
			changed = tx.Where("user_id = ? AND image_id = ?", uid, id).Delete(&model.ImageLike{})
		}
		if changed.Error != nil || changed.RowsAffected == 0 {
			return changed.Error
		}
		if like {
			im.LikeCount++
		} else if im.LikeCount > 0 {
			im.LikeCount--
		}
		return tx.Model(&im).Update("like_count", im.LikeCount).Error
	})
	return im.LikeCount, result(err)
}

func (s Store) CountDownload(ctx context.Context, id uint64) error {
	return s.DB.WithContext(ctx).Model(&model.Image{}).Where("id = ?", id).
		UpdateColumn("download_count", gorm.Expr("download_count + 1")).Error
}

// Quote 仅在日期未命中且调用方明确允许时查询最近一期。Session 隔离两次查询的条件，
// 防止按日期查询的 WHERE 和 ErrRecordNotFound 被带到回退查询中。
func (s Store) Quote(ctx context.Context, date string, latest bool) (model.DailyQuote, error) {
	var q model.DailyQuote
	db := s.DB.WithContext(ctx).Omit("raw_json").Session(&gorm.Session{})
	err := db.Where("quote_date = ?", date).Take(&q).Error
	if latest && errors.Is(err, gorm.ErrRecordNotFound) {
		err = db.Order("quote_date DESC").Take(&q).Error
		q.IsFallback = true
	}
	return q, result(err)
}

func (s Store) SaveQuote(ctx context.Context, q *model.DailyQuote) error {
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "quote_date"}},
		UpdateAll: true,
	}).Create(q).Error
}

func (s Store) ByDate(ctx context.Context, date string) (model.Image, error) {
	var im model.Image
	err := s.DB.WithContext(ctx).Omit("raw_json").Where("bing_date = ?", date).Take(&im).Error
	return im, result(err)
}

// SaveMetadata 按业务日期执行 Upsert。更新字段使用白名单，避免采集时覆盖本地下载信息、点赞数和下载次数。
func (s Store) SaveMetadata(ctx context.Context, im *model.Image) error {
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "bing_date"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"full_start_date", "title", "copyright", "copyright_link",
			"url_base", "uhd_url", "raw_json", "crawled_at", "updated_at",
		}),
	}).Create(im).Error
}

func (s Store) SaveFile(ctx context.Context, im *model.Image) error {
	return s.DB.WithContext(ctx).Model(im).Select(
		"RemoteURL", "LocalPath", "FileName", "MimeType", "FileSize", "Width", "Height",
		"SHA256", "ResolutionTag", "DownloadStatus", "DownloadRetry",
	).Updates(im).Error
}

func (s Store) SaveRun(ctx context.Context, run *model.JobRunLog) error {
	return s.DB.WithContext(ctx).Create(run).Error
}

// Cleanup 每批最多删除 5000 个主键，控制单次事务持有的行锁数量。每条查询均继承任务超时。
func (s Store) Cleanup(ctx context.Context, cutoff time.Time) error {
	const batchSize = 5000
	now := time.Now()
	db := s.DB.WithContext(ctx)
	for _, target := range []struct {
		table  any
		where  string
		before time.Time
	}{
		{&model.RequestLog{}, "created_at < ?", cutoff},
		{&model.EmailCode{}, "expired_at < ?", now},
		{&model.Session{}, "expires_at < ?", now},
		{&model.JobRunLog{}, "created_at < ?", cutoff},
	} {
		for {
			var ids []uint64
			err := db.Model(target.table).Where(target.where, target.before).Limit(batchSize).Pluck("id", &ids).Error
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			if err := db.Delete(target.table, ids).Error; err != nil {
				return err
			}
			if len(ids) < batchSize {
				break
			}
		}
	}
	return nil
}
