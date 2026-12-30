package crawler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

type Files struct {
	Root     *os.Root
	MaxBytes int64
}

// Valid 在采集时流式复核文件长度和 SHA-256。把完整性检查放在任务中，避免每次下载都额外读完整张图。
func (fs Files) Valid(im model.Image) bool {
	if im.DownloadStatus != 1 || im.FileSize > fs.MaxBytes || im.LocalPath == "" {
		return false
	}
	f, err := fs.Root.Open(im.LocalPath)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	// 多读一个字节即可识别被追加内容的文件，无需读到配置上限。
	size, err := io.Copy(h, io.LimitReader(f, im.FileSize+1))
	return err == nil && size == im.FileSize && hex.EncodeToString(h.Sum(nil)) == im.SHA256
}

// Download 按 UHD、1920x1080、源站默认地址的顺序尝试。
// 每次失败只影响当前候选地址，最终成功的地址和分辨率单独保存，保留最初的 UHD 链接。
func (c Client) Download(ctx context.Context, fs Files, im *model.Image) error {
	base := strings.TrimSuffix(im.UHDURL, "_UHD.jpg")
	var err error
	log := pkg.Log(ctx).With("date", im.BingDate)
	for _, candidate := range []struct{ link, tag string }{
		{im.UHDURL, "UHD"},
		{base + "_1920x1080.jpg", "1920x1080"},
		{base, "original"},
	} {
		log.Info("fetching image", "resolution", candidate.tag)
		err = c.get(ctx, candidate.link, func(resp *http.Response) error {
			if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "image/") || resp.ContentLength > fs.MaxBytes {
				return fmt.Errorf("%w: invalid image headers", pkg.Permanent)
			}
			return fs.save(resp.Body, im, candidate.tag)
		})
		if err == nil {
			im.RemoteURL = candidate.link
			im.DownloadStatus = 1
			log.Info("image saved", "file", im.LocalPath, "width", im.Width, "height", im.Height,
				"sha256", im.SHA256, "bytes", im.FileSize)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		im.DownloadRetry++
		log.Warn("image source failed", "resolution", candidate.tag, "error", err)
	}
	im.DownloadStatus = 2
	return err
}

// save 把临时文件放在目标目录，保证 Rename 在同一文件系统内完成。
// 独占创建和随机后缀可防止并发任务写入同一临时文件。失败时 defer 清理，正式文件不受影响。
func (fs Files) save(body io.Reader, im *model.Image, tag string) error {
	d := im.BingDate
	if _, err := pkg.Date(d); err != nil {
		return err
	}
	dir := filepath.Join("bing", d[:4], d[4:6])
	if err := fs.Root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, d+".jpg.tmp."+pkg.ID())
	f, err := fs.Root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
	if err != nil {
		return err
	}
	defer fs.Root.Remove(tmp)
	defer f.Close()
	// 流式写盘并计算摘要。多读一个字节才能区分刚好达到上限与超限。
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, fs.MaxBytes+1))
	if err != nil {
		return err
	}
	if size <= 10240 || size > fs.MaxBytes {
		return errors.New("invalid image size")
	}
	// DecodeConfig 只解析图片头，另行检查 JPEG 结束标记，拦截下载中断但仍可解析尺寸的文件。
	var end [2]byte
	if _, err = f.ReadAt(end[:], size-2); err != nil || end != [2]byte{0xff, 0xd9} {
		return errors.New("incomplete JPEG")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	cfg, err := jpeg.DecodeConfig(f)
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	name := d + "_" + sum[:16] + "_" + tag + ".jpg"
	path := filepath.Join(dir, name)
	if err = fs.Root.Rename(tmp, path); err != nil {
		return err
	}
	im.LocalPath, im.FileName, im.SHA256, im.FileSize = path, name, sum, size
	im.Width, im.Height, im.MimeType, im.ResolutionTag = cfg.Width, cfg.Height, "image/jpeg", tag
	return nil
}
