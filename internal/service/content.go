package service

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
)

type Content struct {
	Store     repository.Store
	Root      *os.Root
	Zone      *time.Location
	downloads sync.WaitGroup
}

type Page struct {
	Items []model.Image `json:"items"`
	Total int64         `json:"total"`
	Page  int           `json:"page"`
	Size  int           `json:"page_size"`
}

func (s *Content) decorate(ctx context.Context, uid uint64, items []model.Image) error {
	ids := make([]uint64, len(items))
	for i, im := range items {
		ids[i] = im.ID
	}
	liked, err := s.Store.Liked(ctx, uid, ids)
	if err != nil {
		return err
	}
	for i, id := range ids {
		items[i].IsLiked = liked[id]
		items[i].DownloadURL = fmt.Sprintf("/api/v1/images/%d/download", id)
	}
	return nil
}

func (s *Content) List(ctx context.Context, uid uint64, f repository.Filter) (Page, error) {
	items, total, err := s.Store.Images(ctx, f)
	if err != nil {
		return Page{}, err
	}
	err = s.decorate(ctx, uid, items)
	return Page{items, total, f.Page, f.Size}, err
}

func (s *Content) Detail(ctx context.Context, uid, id uint64) (model.Image, error) {
	im, err := s.Store.Image(ctx, id)
	if err != nil {
		return im, err
	}
	items := []model.Image{im}
	err = s.decorate(ctx, uid, items)
	return items[0], err
}

// LocalFile 保存打开文件时取得的修改时间，HTTP 层可直接用来处理 If-Modified-Since。
type LocalFile struct {
	*os.File
	Modified time.Time
}

// Download 使用启动时打开的 os.Root 解析相对路径，拒绝绝对路径、跨目录访问和指向根目录外的软链接。
// 返回非空文件时由 Handler 负责关闭。文件缺失或大小不符则保留源地址，供 Handler 返回 302。
func (s *Content) Download(ctx context.Context, id uint64) (model.Image, *LocalFile, error) {
	im, err := s.Store.Image(ctx, id)
	if err != nil {
		return im, nil, err
	}
	if im.DownloadStatus == 1 && im.LocalPath != "" {
		if f, e := s.Root.Open(im.LocalPath); e == nil {
			if st, e := f.Stat(); e == nil && st.Mode().IsRegular() && st.Size() == im.FileSize {
				return im, &LocalFile{File: f, Modified: st.ModTime()}, nil
			}
			f.Close()
		}
	}
	if im.UHDURL == "" {
		return im, nil, pkg.Missing
	}
	return im, nil, nil
}

// RecordDownload 在响应结束后异步递增计数。保留链路 ID，解除原请求取消信号并设置独立超时。
// 关机时先结束 HTTP 请求，再调用 Wait，确保所有计数任务完成后才关闭数据库。
func (s *Content) RecordDownload(ctx context.Context, id uint64) {
	s.downloads.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := s.Store.CountDownload(ctx, id); err != nil {
			pkg.Log(ctx).Error("download count failed", "id", id)
		}
	})
}

func (s *Content) Wait() { s.downloads.Wait() }

type Like struct {
	ImageID uint64 `json:"image_id"`
	Count   uint64 `json:"like_count"`
	Liked   bool   `json:"is_liked"`
}

func (s *Content) SetLike(ctx context.Context, uid, id uint64, on bool) (Like, error) {
	n, err := s.Store.SetLike(ctx, uid, id, on)
	return Like{id, n, on}, err
}

func (s *Content) Quote(ctx context.Context, date string, latest bool) (model.DailyQuote, error) {
	if date == "" {
		date = time.Now().In(s.Zone).Format("20060102")
	}
	return s.Store.Quote(ctx, date, latest)
}
