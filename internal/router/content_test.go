package router_test

import (
	"strings"
	"testing"
	"time"

	"codex-pro/internal/model"
)

func TestImages(t *testing.T) {
	f := setup(t)
	f.image(t)
	f.db.Create(&model.Image{BingDate: "20261228", Copyright: "雪山", DownloadStatus: 2, RawJSON: "{}"})
	for _, q := range []string{
		"page=0", "page_size=101", "start_date=20260231",
		"start_date=20261229&end_date=20261201", "only_downloaded=bad",
	} {
		f.call(t, "GET", "/images?"+q, "", "", 400)
	}
	path := "/images?keyword=雪山&start_date=2026-12-28&end_date=20261229" +
		"&page_size=1&page=2&only_downloaded=false"
	data := f.call(t, "GET", path, "", "", 200)
	if data["total"] != float64(2) || data["items"].([]any)[0].(map[string]any)["date"] != "20261228" {
		t.Fatal(data)
	}
	if f.call(t, "GET", "/images", "", "", 200)["total"] != float64(1) {
		t.Fatal("default filter")
	}
}

func TestImagesEmptyPage(t *testing.T) {
	f := setup(t)
	f.image(t)
	token := f.login(t)
	for _, auth := range []string{"", token} {
		data := f.call(t, "GET", "/images?page=2&page_size=1", "", auth, 200)
		items, ok := data["items"].([]any)
		if !ok || len(items) != 0 || data["total"] != float64(1) {
			t.Fatal(data)
		}
	}
}

func TestImageDetail(t *testing.T) {
	f := setup(t)
	f.image(t)
	f.call(t, "GET", "/images/0", "", "", 400)
	f.call(t, "GET", "/images/2", "", "", 404)
	data := f.call(t, "GET", "/images/1", "", "", 200)
	if data["download_url"] != "/api/v1/images/1/download" || data["is_liked"] != false || data["local_path"] != nil {
		t.Fatal(data)
	}
}

func TestDownload(t *testing.T) {
	f := setup(t)
	f.image(t)
	f.call(t, "GET", "/images/2/download", "", "", 404)
	const path = "/images/1/download"
	if w := f.request("GET", path, "", ""); w.Code != 302 {
		t.Fatal(w.Code)
	}
	if err := f.content.Root.WriteFile("photo.jpg", []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	w := f.request("GET", path, "", "")
	if w.Code != 200 || w.Body.String() != "0123456789" ||
		w.Header().Get("ETag") != `"abcd"` || w.Header().Get("Content-Length") != "10" ||
		w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal(w)
	}
	w = f.request("GET", path+"?inline=true", "", "", "Range", "bytes=1-3")
	if w.Code != 206 ||
		w.Body.String() != "123" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline") {
		t.Fatal(w)
	}
	if f.request("GET", path, "", "", "If-None-Match", `"abcd"`).Code != 304 {
		t.Fatal("etag")
	}
	f.content.Wait()
	var im model.Image
	f.db.First(&im)
	if im.DownloadCount != 2 {
		t.Fatal(im.DownloadCount)
	}
	for _, r := range f.logs {
		if r.ResponseBody != "" {
			t.Fatal("download body logged")
		}
	}
	f.db.Model(&im).Update("local_path", "../outside.jpg")
	if f.request("GET", path, "", "").Code != 302 {
		t.Fatal("unsafe path")
	}
}

func TestPutLike(t *testing.T) {
	f := setup(t)
	f.image(t)
	f.call(t, "PUT", "/images/1/like", "", "", 401)
	token := f.login(t)
	f.call(t, "PUT", "/images/2/like", "", token, 404)
	for range 2 {
		data := f.call(t, "PUT", "/images/1/like", "", token, 200)
		if data["like_count"] != float64(1) || data["is_liked"] != true {
			t.Fatal(data)
		}
	}
	detail := f.call(t, "GET", "/images/1", "", token, 200)
	list := f.call(t, "GET", "/images", "", token, 200)
	first := list["items"].([]any)[0].(map[string]any)
	if detail["is_liked"] != true || first["is_liked"] != true {
		t.Fatal("missing liked state")
	}
}

func TestDeleteLike(t *testing.T) {
	f := setup(t)
	f.image(t)
	f.call(t, "DELETE", "/images/1/like", "", "", 401)
	token := f.login(t)
	f.call(t, "PUT", "/images/1/like", "", token, 200)
	for range 2 {
		data := f.call(t, "DELETE", "/images/1/like", "", token, 200)
		if data["like_count"] != float64(0) || data["is_liked"] != false {
			t.Fatal(data)
		}
	}
}

func TestDailyQuotes(t *testing.T) {
	f := setup(t)
	now := time.Now().UTC()
	today := now.Format("20060102")
	f.db.Create(&model.DailyQuote{QuoteDate: today, Content: "Test", Note: "测试", RawJSON: "{}"})
	for _, path := range []string{
		"/daily-quotes",
		"/daily-quotes?date=" + today,
		"/daily-quotes?date=" + now.Format(time.DateOnly),
	} {
		data := f.call(t, "GET", path, "", "", 200)
		if data["date"] != today || data["is_fallback"] != false || data["note"] != "测试" {
			t.Fatal(data)
		}
	}
	f.call(t, "GET", "/daily-quotes?date=20261301", "", "", 400)
	f.call(t, "GET", "/daily-quotes?date=19990101", "", "", 404)
	data := f.call(t, "GET", "/daily-quotes?date=19990101&fallback_latest=true", "", "", 200)
	if data["is_fallback"] != true || data["date"] != today {
		t.Fatal(data)
	}
}
