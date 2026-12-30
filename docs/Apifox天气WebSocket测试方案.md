# Apifox 天气 WebSocket 测试方案

适用于本项目的 `/api/v1/weather/ws`。目标是验证首条天气、跨连接主动推送、定时刷新、Redis 单条缓存和 MySQL 历史记录。

## 一、先确认本机天气服务已启用

本次检查时，本机 8080 正在监听，普通 HTTP 探测返回 503。启动日志显示 `weather disabled, missing APP_WEATHER_AMAP_KEY`。项目根目录的 `.env` 已有非空的同名配置，但本机直接运行 Go 程序不会自动加载 Compose 的 `.env`。尚未验证该 Key 能否成功调用高德。

- **IDE 启动**　编辑当前服务的运行配置，在 Environment variables 中设置 `APP_WEATHER_AMAP_KEY`，或者让运行配置加载本机对应环境文件。保留现有数据库、Redis、JWT 等必要配置，重启整个服务进程。不要将密钥保存在可提交的共享配置中。
- **终端启动**　在项目根目录执行下面的命令。示例针对本机 zsh，仅从项目 `.env` 读取单行、无引号的高德 Key。需要沿用本地开发环境的其他变量，先停止原先占用 8080 的开发实例，避免重复启动。

```sh
export APP_WEATHER_AMAP_KEY="$(sed -n 's/^APP_WEATHER_AMAP_KEY=//p' .env | tail -n 1)"
test -n "$APP_WEATHER_AMAP_KEY" && make run
```

- **Docker Compose 启动**　如果服务由 Compose 管理，在项目根目录确认 `.env` 配置后运行 `make deploy`。仅重载旧进程不会注入新的环境变量。使用 `docker compose port app 8080` 查看实际映射端口。
- **密钥使用**　高德 Web 服务 Key 只给后端。天气实况和预报使用天气查询权限，中文地址还需要地理编码权限。Apifox 中不添加高德 Key、数据库密码或 Redis 密码。

另开终端做一次只读探测。该命令不升级协议，不会选中北京或触发地区切换。

```sh
curl --noproxy '*' -i --max-time 5 http://127.0.0.1:8080/api/v1/weather/ws
```

| 结果 | 含义 |
| --- | --- |
| HTTP 426 | 已到达 WebSocket 握手校验，普通 HTTP 缺少升级头。可以继续用 Apifox 测试。不能据此判断高德 Key 有效 |
| HTTP 503，业务码 50300 | 检查新进程启动日志是否仍提示缺少 Key，或服务是否正在退出 |
| HTTP 404 | 检查端口、路径、代理转发和正在运行的程序版本 |
| 无法连接 | 检查进程是否已启动、端口映射和本地代理 |

**调度检查**　[服务代码](../internal/service/weather.go) 和[调度器](../internal/job/scheduler.go) 共用 10 分钟的 `WeatherInterval`。启用天气后，确认启动日志中 `job=weather` 的 `spec` 为 `*/10 * * * *`。

## 二、在 Apifox 中配置

建议使用 Apifox 桌面客户端。打开项目，点击左侧 **＋ → 新建 WebSocket 接口**，粘贴完整 URL，按下表配置后点 **连接**。在下方 **Messages** 时间线点击收到的消息查看详情。修改握手参数需先断开，再重新连接。参见 [Apifox WebSocket 调试官方说明](https://docs.apifox.com/websocket)。

| 配置项 | 填写内容 |
| --- | --- |
| 接口名称 | 天气推送 · 北京默认 |
| 接口类型 | WebSocket，选择原生 WebSocket，勿选 Socket.IO |
| 本机完整 URL | `ws://127.0.0.1:8080/api/v1/weather/ws` |
| 握手 | HTTP/1.1 GET，升级相关请求头由客户端生成 |
| Params | 默认北京时留空。指定地区时只添加一个 `address` |
| Headers | 默认留空。需要追踪时可加 `X-Request-Id`，例如 `apifox-weather-A` |
| Origin | 默认不手动添加。若客户端自动携带且被拒绝，可在本地直连时使用与目标匹配的 `http://127.0.0.1:8080` |
| Auth / Cookies | 无需认证，不继承项目的 Bearer Token，不需要 Cookie |
| 子协议 | 留空 |
| Body / Message | 留空，不点发送。服务端只接受协议控制帧 |
| 心跳 | 关闭自定义文本或 JSON 心跳。服务每 25 秒发协议 Ping，等待 Pong 最长 5 秒 |
| 观察时间 | 首帧允许约 15 秒处理时间。验证定时更新时跨过下一个调度点，再留出处理时间 |

### 可直接复制的地址

| 场景 | 完整 URL |
| --- | --- |
| 默认北京 | `ws://127.0.0.1:8080/api/v1/weather/ws` |
| 北京编码 | `ws://127.0.0.1:8080/api/v1/weather/ws?address=110000` |
| 上海编码 | `ws://127.0.0.1:8080/api/v1/weather/ws?address=310000` |
| 上海市，已做 URL 编码 | `ws://127.0.0.1:8080/api/v1/weather/ws?address=%E4%B8%8A%E6%B5%B7%E5%B8%82` |
| 深圳编码 | `ws://127.0.0.1:8080/api/v1/weather/ws?address=440300` |
| 局域网示例 | `ws://192.168.1.100:8080/api/v1/weather/ws?address=310000` |
| 生产 HTTPS 入口示例 | `wss://api.example.com/api/v1/weather/ws?address=310000` |

局域网 IP、生产域名为占位示例。若 Apifox 与服务在不同主机，替换为后端可达地址。生产代理需支持 WebSocket Upgrade，建议空闲超时至少 60 秒。

### 唯一业务参数

| 名称 | 位置 | 类型 | 必填 | 示例 |
| --- | --- | --- | --- | --- |
| `address` | Query / Params | String | 否 | `上海市`、`上海市浦东新区`、`310000` |

- 省略、空字符串、全空格、`北京` 或 `北京市` 会选择 `110000`。纯数字须为首位非零的六位行政区编码，格式正确仍需高德有对应天气数据。
- 最多 128 个字符。中文放在 Params 里直接填原文，不加引号。直接粘贴带参 URL 时检查 Params 中只有一行 `address`，不要再添加第二行或重复编码。
- 不支持 `city`、`adcode`、`key`、`token`、`lat`、`lng` 等额外查询参数。检查是否继承了项目公共参数。优先使用地区名或编码，避免把详细住址放入 URL。
- 可把 Apifox 环境变量 `weather_ws_base` 设为 `ws://127.0.0.1:8080`，接口地址填 `{{weather_ws_base}}/api/v1/weather/ws`，再在 Params 中管理地区。

## 三、判断是否连接成功

先看握手是否为 **HTTP 101 Switching Protocols**，再看首条 JSON 的 **code 是否为 0**。101 只说明连接升级成功。即使握手成功，也可能收到一条业务错误消息后断开。

以下为示例数据，不代表当前天气。

```json
{
  "code": 0,
  "message": "ok",
  "request_id": "apifox-weather-A",
  "data": {
    "region": "北京市",
    "province": "北京",
    "adcode": "110000",
    "temperature": 6,
    "condition": "晴",
    "temp_max": 9,
    "temp_min": -2,
    "humidity": 42,
    "wind_direction": "西北",
    "wind_power": "3",
    "report_time": "2026-12-29T09:55:00+08:00",
    "forecast_time": "2026-12-29T08:00:00+08:00",
    "crawled_at": "2026-12-29T10:00:00+08:00",
    "daily": [
      {"date":"2026-12-29","day_weather":"晴","night_weather":"多云","temp_max":9,"temp_min":-2},
      {"date":"2026-12-30","day_weather":"多云","night_weather":"阴","temp_max":7,"temp_min":-3}
    ]
  }
}
```

| 字段 | 检查重点 |
| --- | --- |
| `request_id` | 同一连接的消息沿用握手 ID，不同连接可以不同 |
| `region`、`province`、`adcode` | 所选地区及六位编码，编码是字符串 |
| `temperature`、`condition` | 当前摄氏温度和天气现象，允许零度与负数 |
| `temp_max`、`temp_min` | 当日白天、夜间预报温度的较高和较低值，与当天 `daily` 对应。不能要求实况温度一定落在预报区间内 |
| `humidity`、`wind_direction`、`wind_power` | 相对湿度为百分比或 null，风力为字符串 |
| `report_time`、`forecast_time` | 高德实况、预报发布时间。连续采集时可以相同 |
| `crawled_at` | 后端采集时间。验证同地区定时推送主要比较它 |
| `daily` | 按北京时间从当日开始的逐日预报，天数以高德有效数据为准 |

## 四、验证主动推送

**在开发或隔离环境里操作。** 同一 Redis 前缀下所有连接共享一个当前地区。新连接省略地址会切回北京，断开连接不会恢复前一个地区。测试前记下需要恢复的地区。

### 用例 A　双窗口切换，无需等待定时任务

1. 新建窗口 A，连接默认北京 URL。可选设置 `X-Request-Id=apifox-weather-A`。确认收到 `110000`，保持连接，之后不要操作 A。
2. 新建独立窗口 B，连接上海编码 URL。可选设置 `X-Request-Id=apifox-weather-B`。确认 B 首帧为 `310000`。
3. 回到 A 查看 Messages。A 没有发送消息、没有重连，却收到上海天气。两边 `data.adcode` 和 `data.crawled_at` 一致，A 的 `request_id` 保持原值。这是服务端主动推送的直接证据。
4. 断开 B。A 应继续订阅上海。若要恢复北京，令 B 去掉地址后重新连接，A 也应立即变回北京。

### 用例 B　定时刷新

1. 保持 A 在线，记录当前 `adcode` 和 `crawled_at`，期间不要再切换地区。
2. 调度按每小时的第 0、10、20、30、40、50 分钟对齐。例如 10:03 建连，下一次计划采集为 10:10。
3. 采集成功后，A 应收到同地区的新消息，`crawled_at` 增大。温度与 `report_time` 不变也可以通过。Ping/Pong 不是天气更新。
4. 定时任务失败时旧数据保留，不会把错误天气推给在线连接。检查任务日志，排除上游或缓存故障。

### 用例 C　重复订阅与地区名称解析

- 同一窗口内对同一地区重复建连，新连接各有首帧，原连接不应重复收到完全相同的天气，数据库不重复插入。
- 单独用 `address=上海市` 测试地理编码。若名称失败但 `310000` 成功，重点检查地址解析权限与返回结果。
- 先断开后修改 Params 并重新连接。不要向 Message 发送 `{"address":"上海市"}` 或文本 `ping`，服务端会按策略关闭连接，通常为关闭码 1008。

## 五、异常与排查

| 现象或测试输入 | 预期与处理 |
| --- | --- |
| `?address=123`、`?address=110000&address=310000`、`?city=北京` | 握手 HTTP 400，参数错误，原地区不变 |
| HTTP 403 | 检查 Origin 与 `server.allowed_origins`，桌面客户端优先不添加 Origin |
| HTTP 426 | 检查是否用了普通 HTTP 调试、代理是否转发 Upgrade |
| HTTP 429 | 默认每个进程每个 IP 每小时 120 次握手，停止高频重连 |
| HTTP 503 | 先检查服务启动时是否读到高德 Key |
| 101 后收到 `40000` / `40400` | 地址有歧义或查无匹配，改用明确的行政区编码 |
| 101 后收到 `50200` | 检查高德 Web 服务 Key、权限、配额、出网、实况和当日预报是否齐全 |
| 101 后收到 `50300` | 检查 Redis、锁竞争、读写与发布权限 |
| 101 后收到 `50000` | 检查 MySQL 连通性、天气表迁移及服务端日志 |
| 约 30 秒后断开 | 检查协议 Pong、代理超时和客户端是否发送了普通文本心跳 |
| 有首帧但无更新 | 用双窗口先验证切换，再排查任务、Redis 订阅、发布权限和代理连接 |

## 六、可选的存储核对

使用现有数据库客户端连接项目的 `app` 库，以下均为只读查询。

```sql
SELECT adcode, region, slot, temperature, temp_max, temp_min,
       `condition`, report_time, crawled_at
FROM app.codex_weather
ORDER BY id DESC
LIMIT 10;

SELECT name, `trigger`, status, started_at, finished_at, error_msg
FROM app.codex_job_run_log
WHERE name = 'weather'
ORDER BY id DESC
LIMIT 10;
```

在 Redis 客户端执行以下命令。Compose 部署可先运行 `docker compose exec redis redis-cli`。

```text
GET codex:weather:current
TTL codex:weather:current
PUBSUB NUMSUB codex:weather:updated
```

- Redis 结果中 `weather` 对象应与最新 WebSocket 消息的 `data` 一致。正常写入后 TTL 为 -1。切换地区后同一键被整体覆盖。
- Pub/Sub 频道的订阅数反映服务端订阅连接数，与 Apifox 窗口数无直接对应关系。不要手工修改天气键或向频道发布消息。
- 结束后按原地区重新建立一次连接，确认其他窗口同步恢复，再断开测试连接。
