package crawler

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"codex-pro/internal/model"
	"codex-pro/internal/pkg"
)

type Amap struct {
	Client Client
	Key    string
}

// 高德发布时间和预报日期按北京时间解释，与服务器所在时区无关。
var beijingTime = time.FixedZone("CST", 8*60*60)
var adcode = regexp.MustCompile(`^[1-9][0-9]{5}$`)

func ValidAdcode(code string) bool { return adcode.MatchString(code) }

type amapResponse struct {
	Status, Infocode string
	Geocodes         []struct{ Adcode string }
	Lives            []struct {
		Adcode, Province, City, Weather, Temperature, WindDirection, WindPower, Humidity, ReportTime string
	}
	Forecasts []struct {
		Adcode, ReportTime string
		Casts              []struct{ Date, DayWeather, NightWeather, DayTemp, NightTemp string }
	}
}

func (a Amap) get(ctx context.Context, path string, params url.Values) (amapResponse, error) {
	var data amapResponse
	params.Set("key", a.Key)
	params.Set("output", "JSON")
	// 查询串含地址和 Key。复用连接池但禁用重定向，不将含完整 URL 的网络错误传给任务日志。
	client := a.Client
	client.HTTP = &http.Client{
		Transport: client.HTTP.Transport,
		Timeout:   client.HTTP.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	_, err := client.json(ctx, "https://restapi.amap.com/v3/"+path+"?"+params.Encode(), &data)
	if err != nil || data.Status != "1" || data.Infocode != "" && data.Infocode != "10000" {
		return amapResponse{}, pkg.Upstream
	}
	return data, nil
}

func (a Amap) Geocode(ctx context.Context, address string) (string, error) {
	data, err := a.get(ctx, "geocode/geo", url.Values{"address": {address}})
	if err != nil {
		return "", err
	}
	if len(data.Geocodes) == 0 {
		return "", pkg.Missing
	}
	code := data.Geocodes[0].Adcode
	if !ValidAdcode(code) {
		return "", pkg.Upstream
	}
	for _, g := range data.Geocodes[1:] {
		if g.Adcode != code {
			return "", pkg.BadInput
		}
	}
	return code, nil
}

func temperature(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func (a Amap) Weather(ctx context.Context, code string, now time.Time) (model.Weather, error) {
	var w model.Weather
	live, err := a.get(ctx, "weather/weatherInfo", url.Values{"city": {code}, "extensions": {"base"}})
	if err != nil {
		return w, err
	}
	if len(live.Lives) == 0 {
		return w, pkg.Missing
	}
	l := live.Lives[0]
	temp, ok := temperature(l.Temperature)
	report, err := time.ParseInLocation(time.DateTime, l.ReportTime, beijingTime)
	if !ok || err != nil || l.Adcode != code || l.City == "" || l.Weather == "" {
		return w, pkg.Upstream
	}
	data, err := a.get(ctx, "weather/weatherInfo", url.Values{"city": {code}, "extensions": {"all"}})
	if err != nil || len(data.Forecasts) == 0 || data.Forecasts[0].Adcode != code {
		return w, pkg.Upstream
	}
	f := data.Forecasts[0]
	issued, err := time.ParseInLocation(time.DateTime, f.ReportTime, beijingTime)
	if err != nil {
		return w, pkg.Upstream
	}
	w = model.Weather{
		Region:        l.City,
		Province:      l.Province,
		Adcode:        code,
		Temperature:   temp,
		Condition:     l.Weather,
		WindDirection: l.WindDirection,
		WindPower:     l.WindPower,
		ReportTime:    report,
		ForecastTime:  issued,
		CrawledAt:     now.In(beijingTime),
	}
	if humidity, err := strconv.Atoi(l.Humidity); err == nil && humidity >= 0 && humidity <= 100 {
		w.Humidity = &humidity
	}
	// 跨零点时首条预报可能仍是昨天。按日期选当天，不能用明天的预报或零值填充高低温。
	today := w.CrawledAt.Format(time.DateOnly)
	for _, cast := range f.Casts {
		if _, err := time.Parse(time.DateOnly, cast.Date); err != nil || cast.Date < today {
			continue
		}
		day, dok := temperature(cast.DayTemp)
		night, nok := temperature(cast.NightTemp)
		if !dok || !nok {
			continue
		}
		w.Daily = append(w.Daily, model.Forecast{
			Date:         cast.Date,
			DayWeather:   cast.DayWeather,
			NightWeather: cast.NightWeather,
			TempMax:      max(day, night),
			TempMin:      min(day, night),
		})
	}
	if len(w.Daily) == 0 || w.Daily[0].Date != today {
		return model.Weather{}, pkg.Upstream
	}
	w.TempMax, w.TempMin = w.Daily[0].TempMax, w.Daily[0].TempMin
	return w, nil
}
