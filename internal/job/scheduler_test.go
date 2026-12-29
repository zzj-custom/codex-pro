package job

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"codex-pro/internal/config"
	"codex-pro/internal/crawler"
	"codex-pro/internal/model"
	"codex-pro/internal/repository"
)

// 替换 HTTP 传输层，保留真实请求构造、重试、图片校验和数据库写入路径。
type transport func(*http.Request) *http.Response

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req), nil }
func response(status int, mime string, b []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b))}
}

func scheduler(t *testing.T, rt transport) *Scheduler {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if err = model.Migrate(db); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	cfg := config.Config{Crawler: config.Crawler{RetryCount: 1, RetryBackoff: time.Millisecond, UserAgent: "codex-test", Bing: config.Bing{APIURL: "https://example.org/api", Mkt: "zh-CN"}, Iciba: config.Iciba{APIURL: "https://example.org/quote"}}, Cron: config.Cron{Timeout: time.Second}}
	return &Scheduler{Config: cfg, Zone: time.UTC, Store: repository.Store{DB: db}, Files: crawler.Files{Root: root, MaxBytes: 1 << 20}, Client: crawler.Client{Config: cfg.Crawler, HTTP: &http.Client{Transport: rt}}}
}

func jpegBytes(t *testing.T) []byte {
	// 固定序列的噪声图片可稳定超过最小体积限制，不依赖外部图片文件。
	im := image.NewGray(image.Rect(0, 0, 256, 256))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range im.Pix {
		im.Pix[i] = byte(r.Uint32())
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const metadata = `{"images":[{"startdate":"20261229","urlbase":"/th?id=OHR.Test","url":"ignored","title":"雪山"}]}`

func TestBingDownloadAndUpsert(t *testing.T) {
	for _, tag := range []string{"UHD", "1920x1080"} {
		t.Run(tag, func(t *testing.T) {
			data := jpegBytes(t)
			downloads := 0
			s := scheduler(t, func(req *http.Request) *http.Response {
				if req.UserAgent() != "codex-test" || req.Referer() != "https://example.org/" {
					t.Fatal("headers")
				}
				if req.URL.Path == "/api" {
					if req.URL.Query().Get("mkt") != "zh-CN" {
						t.Fatal(req.URL)
					}
					return response(200, "application/json", []byte(metadata))
				}
				if !strings.HasSuffix(req.URL.String(), "_"+tag+".jpg") {
					return response(404, "text/html", nil)
				}
				downloads++
				return response(200, "image/jpeg", data)
			})
			ctx := t.Context()
			if _, err := s.bing(ctx, "20261229", false); err != nil {
				t.Fatal(err)
			}
			im, err := s.Store.ByDate(ctx, "20261229")
			if err != nil || !s.Files.Valid(im) || im.Width != 256 || im.Height != 256 || im.ResolutionTag != tag || len(im.SHA256) != 64 {
				t.Fatal(im, err)
			}
			if err = s.Store.CountDownload(ctx, im.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = s.bing(ctx, "20261229", false); err != nil {
				t.Fatal(err)
			}
			again, err := s.Store.ByDate(ctx, "20261229")
			if err != nil || downloads != 1 || again.ID != im.ID || again.DownloadCount != 1 {
				t.Fatal("non-idempotent refresh", again, err)
			}
			// 保留文件名但修改内容，启动补抓应识别哈希不一致并修复。
			if err = s.Files.Root.WriteFile(im.LocalPath, []byte("damaged"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = s.bing(ctx, "20261229", true); err != nil || downloads != 2 || !s.Files.Valid(im) {
				t.Fatal("repair failed", err)
			}
		})
	}
}

func TestBingInvalidFileAndRunLog(t *testing.T) {
	s := scheduler(t, func(req *http.Request) *http.Response {
		if req.URL.Path == "/api" {
			return response(200, "application/json", []byte(metadata))
		}
		return response(200, "image/jpeg", bytes.Repeat([]byte{1}, 20000))
	})
	s.run(context.Background(), "bing", "manual")
	im, err := s.Store.ByDate(t.Context(), "20261229")
	if err != nil || im.DownloadStatus != 2 {
		t.Fatal(im, err)
	}
	dir, err := s.Files.Root.Open("bing/2026/12")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if files, err := dir.ReadDir(-1); err != nil || len(files) > 0 {
		t.Fatal("temporary file leaked")
	}
	var run model.JobRunLog
	if s.Store.DB.First(&run).Error != nil || run.Status != "failed" {
		t.Fatal("missing run log")
	}
}

func TestQuoteRetryAndUpsert(t *testing.T) {
	calls := 0
	s := scheduler(t, func(*http.Request) *http.Response {
		calls++
		if calls == 1 {
			return response(503, "text/plain", nil)
		}
		return response(200, "application/json", []byte(`{"dateline":"2026-12-29","content":"Snow","note":"雪","love":12,"picture2":"second","tts":"voice"}`))
	})
	for _, missing := range []bool{false, false, true} {
		if err := s.quote(t.Context(), "20261229", missing); err != nil {
			t.Fatal(err)
		}
	}
	q, err := s.Store.Quote(t.Context(), "20261229", false)
	if err != nil || q.Note != "雪" || q.TTS != "voice" || q.Picture2 != "second" || q.LikeCountRaw != "12" || calls != 3 {
		t.Fatal(q, calls, err)
	}
}
