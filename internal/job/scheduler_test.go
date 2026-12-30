package job

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"codex-pro/internal/config"
	"codex-pro/internal/crawler"
	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
	"codex-pro/internal/repository"
	"codex-pro/internal/service"
)

// 替换 HTTP 传输层，保留真实请求构造、重试、图片校验和数据库写入路径。
type transport func(*http.Request) *http.Response

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req), nil }

func response(status int, mime string, b []byte) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": {mime}},
		Body:          io.NopCloser(bytes.NewReader(b)),
		ContentLength: int64(len(b)),
	}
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
	cfg := config.Config{
		Crawler: config.Crawler{
			RetryCount:   1,
			RetryBackoff: time.Millisecond,
			UserAgent:    "codex-test",
			Bing:         config.Bing{APIURL: "https://example.org/api", Mkt: "zh-CN"},
			Iciba:        config.Iciba{APIURL: "https://example.org/quote"},
		},
		Cron: config.Cron{Timeout: time.Second},
	}
	return &Scheduler{
		Config: cfg,
		Zone:   time.UTC,
		Store:  repository.Store{DB: db},
		Files:  crawler.Files{Root: root, MaxBytes: 1 << 20},
		Client: crawler.Client{Config: cfg.Crawler, HTTP: &http.Client{Transport: rt}},
	}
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
			if err != nil || !s.Files.Valid(im) || im.Width != 256 ||
				im.Height != 256 || im.ResolutionTag != tag || len(im.SHA256) != 64 {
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

func TestRunLogOmitsUpstreamURL(t *testing.T) {
	s := scheduler(t, func(*http.Request) *http.Response {
		// 模拟传输层失败，net/http 返回的错误会带上完整查询串。
		return nil
	})
	s.Client.Config.Bing.APIURL += "?key=fixture"
	s.run(t.Context(), "bing", "manual")
	var run model.JobRunLog
	if err := s.Store.DB.First(&run).Error; err != nil || run.Status != "failed" ||
		run.ErrorMsg == "" || strings.Contains(run.ErrorMsg, "fixture") {
		t.Fatal("unexpected upstream error log", err)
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
		return response(200, "application/json", []byte(`{
			"dateline":"2026-12-29","content":"Snow","note":"雪",
			"love":12,"picture2":"second","tts":"voice"
		}`))
	})
	for _, missing := range []bool{false, false, true} {
		if err := s.quote(t.Context(), "20261229", missing); err != nil {
			t.Fatal(err)
		}
	}
	q, err := s.Store.Quote(t.Context(), "20261229", false)
	if err != nil || q.Note != "雪" || q.TTS != "voice" ||
		q.Picture2 != "second" || q.LikeCountRaw != "12" || calls != 3 {
		t.Fatal(q, calls, err)
	}
}

type weatherCache struct {
	repository.WeatherCache
	owner, data string
	failPublish bool
	reads       int
}

func (c *weatherCache) Get(context.Context, string) (string, error) {
	c.reads++
	return c.data, nil
}

func (c *weatherCache) Reserve(_ context.Context, _, owner string, _ time.Duration) (bool, error) {
	if c.owner != "" {
		return false, nil
	}
	c.owner = owner
	return true, nil
}
func (c *weatherCache) Remove(_ context.Context, _, owner string) error {
	if owner == c.owner {
		c.owner = ""
	}
	return nil
}
func (c *weatherCache) PublishWeather(_ context.Context, owner, data string) error {
	if owner != c.owner || c.failPublish {
		return pkg.WeatherUnavailable
	}
	c.data = data
	return nil
}

func TestWeatherLockWaitDoesNotPollSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &weatherCache{owner: "other"}
		weather := service.Weather{Cache: cache, Timeout: time.Second}
		_, err := weather.Select(t.Context(), "上海市")
		if err != pkg.WeatherUnavailable || cache.reads != 1 || cache.owner != "other" {
			t.Fatal("unexpected lock wait", err, cache.reads)
		}
	})
}

func TestWeatherSchedule(t *testing.T) {
	// 使用虚拟时钟运行真实 cron，不等待十分钟，也不向第三方发请求。
	synctest.Test(t, func(t *testing.T) {
		var calls []string
		invalid := false
		s := scheduler(t, func(req *http.Request) *http.Response {
			q := req.URL.Query()
			if req.URL.Host != "restapi.amap.com" || req.URL.Scheme != "https" ||
				q.Get("key") != "fixture" || q.Get("output") != "JSON" {
				t.Error("invalid amap request")
			}
			if req.URL.Path == "/v3/geocode/geo" && q.Get("address") == "上海市" {
				return response(200, "application/json", []byte(`{"status":"1","geocodes":[{"adcode":"310000"}]}`))
			}
			if req.URL.Path != "/v3/weather/weatherInfo" {
				t.Error("unexpected amap path")
			}
			code := q.Get("city")
			calls = append(calls, code+":"+q.Get("extensions"))
			city := map[string]string{"110000": "北京市", "310000": "上海市"}[code]
			body := fmt.Sprintf(`{"status":"1","infocode":"10000","lives":[{
				"city":"%s","adcode":"%s","weather":"晴","temperature":"-1.5",
				"humidity":"70","reporttime":"2000-01-01 07:55:00"
			}]}`, city, code)
			if q.Get("extensions") == "all" {
				today := "2000-01-01"
				if invalid {
					today = "2000-01-03"
				}
				body = fmt.Sprintf(`{"status":"1","forecasts":[{
					"adcode":"%s","reporttime":"2000-01-01 07:50:00","casts":[
						{"date":"1999-12-31","daytemp":"8","nighttemp":"3"},
						{"date":"%s","daytemp":"-3","nighttemp":"0"},
						{"date":"2000-01-02","daytemp":"2","nighttemp":"1"}
					]
				}]}`, code, today)
			}
			return response(200, "application/json", []byte(body))
		})
		c := new(weatherCache)
		s.Weather = &service.Weather{
			Store:   s.Store,
			Cache:   c,
			Source:  crawler.Amap{Client: s.Client, Key: "fixture"},
			Timeout: time.Second,
		}
		s.Config.Cron = config.Cron{
			Timeout:     time.Minute,
			BingSpec:    "0 0 * * *",
			QuoteSpec:   "0 0 * * *",
			CleanupSpec: "0 0 * * *",
		}
		s.run(t.Context(), "weather", "startup")
		if !strings.Contains(c.data, "北京市") {
			t.Fatal("default city missing")
		}
		w, err := s.Weather.Select(t.Context(), "上海市")
		if err != nil || w.Adcode != "310000" || w.TempMax != 0 || w.TempMin != -3 ||
			w.Temperature != -1.5 || len(w.Daily) != 2 || w.Humidity == nil || *w.Humidity != 70 {
			t.Fatal(w, err)
		}
		s.run(t.Context(), "weather", "startup")
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		s.Stop()
		if strings.Join(calls, ",") != "110000:base,110000:all,310000:base,310000:all,310000:base,310000:all" {
			t.Fatal(calls)
		}
		good := c.data
		invalid = true
		time.Sleep(10 * time.Minute)
		s.run(t.Context(), "weather", "cron")
		var run model.JobRunLog
		var n int64
		if c.data != good || s.Store.DB.Last(&run).Error != nil ||
			run.Status != "failed" || s.Store.DB.Model(&model.Weather{}).Count(&n).Error != nil || n != 3 {
			t.Fatal("invalid forecast was published", run, n)
		}
		// 入库成功、缓存失败后重试应从同一窗口恢复，不重复访问高德。
		invalid = false
		c.failPublish = true
		if s.Weather.Refresh(t.Context()) != pkg.WeatherUnavailable || c.data != good {
			t.Fatal("cache error ignored")
		}
		before := len(calls)
		c.failPublish = false
		if err = s.Weather.Refresh(t.Context()); err != nil || len(calls) != before || c.data == good {
			t.Fatal("snapshot recovery", err)
		}
	})
}
