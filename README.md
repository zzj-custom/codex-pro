# 每日图片、每日一言与天气服务

Go 1.27、Gin、GORM、MySQL 8.4 和 Redis 7。提供必应壁纸采集、金山词霸每日一言、高德天气推送、邮箱验证码登录和图片点赞。接口契约见 [需求文档第 8 节](后端服务需求文档.md)。

## Docker 部署

在安装了 Docker Compose、Make 和 OpenSSL 的机器上进入项目根目录。执行 `make init-env` 生成只允许当前用户读写的 `.env`。已有文件不会被覆盖。文件包含随机生成的数据库密码、Redis 密码和 JWT 密钥。请妥善保管，数据库卷首次初始化后需继续使用原密码。

在 `.env` 填写 `APP_SMTP_USERNAME` 和 `APP_SMTP_PASSWORD`，分别为发件邮箱和 SMTP 授权码。默认使用 QQ 邮箱的 465 端口。其他服务商可设置 `APP_SMTP_HOST`、`APP_SMTP_PORT` 和 `APP_SMTP_USE_SSL`。587 端口通常需要设置 `APP_SMTP_USE_SSL=false` 以使用 STARTTLS。未配置发件凭据时，发码返回 502 并作废对应验证码，公开查询仍可用。

```sh
make init-env
docker compose config --quiet
make deploy
docker compose ps
docker compose logs --tail=80 app
```

`make deploy` 会创建缺失的本地密钥，执行 `docker compose up -d --build --wait` 并等待健康检查。默认对宿主机开放端口 8080，可用 `APP_PORT` 修改宿主机端口。MySQL 和 Redis 仅通过 Compose 内部网络访问。服务的健康检查请求图片列表，空列表也代表 HTTP 和数据库可用。生产环境请在反向代理上配置 HTTPS、可信代理地址和允许跨域的来源。

### Docker 构建时下载 Go 依赖超时

默认构建先访问 `https://goproxy.cn`，发生 TLS 超时等错误时切换到 `https://proxy.golang.org`。如需改用其他可信代理，可在项目 `.env` 中设置 `GOPROXY`，或临时执行 `GOPROXY='https://proxy.golang.org|https://goproxy.cn' make deploy`。竖线需要用引号保护。代理配置只用于构建，保留 TLS 和 Go 模块校验。

如果 Docker 容器无法访问 Go 代理，但宿主机装有 Go 1.27，可改用 `make deploy-local`。该命令复用宿主机的 Go 模块缓存，编译 Linux 程序，再将程序复制到同一个运行环境中。支持本机与 Docker 目标架构一致的 amd64 和 arm64。缓存完整时可用 `GOPROXY=off make deploy-local` 禁止 Go 联网。Docker 仍需能取得基础镜像和 Alpine 运行依赖。

### 数据持久化

| 数据 | Compose 卷 | 容器路径 |
| --- | --- | --- |
| MySQL | db | `/var/lib/mysql` |
| Redis | cache | `/data` |
| 壁纸 | images | `/app/storage/images/bing/YYYY/MM` |
| 滚动日志 | logs | `/app/logs` |

MySQL 镜像在新卷上创建 `app` 库和 `codex` 用户，应用默认自动迁移 9 张表。除需求列出的 8 张表外，`codex_session` 记录会话有效期，使 Redis 不可用期间的登出也能生效。接口采用固定 HS256 的 JWT，验证码用 HMAC-SHA256 摘要存储。轮换 `APP_JWT_SECRET` 会使在用令牌和未使用的验证码失效。

## 配置与调度

应用先读 [基础配置](configs/config.toml)，再合并 `-config` 指向的同目录配置，最后读取进程环境变量。开发和生产配置仅记录差异。环境变量命名以 `APP_` 开头，例如 `APP_CRAWLER_HTTP_TIMEOUT=10s`、`APP_SERVER_ALLOWED_ORIGINS=https://example.com`。JWT 密钥使用 `APP_JWT_SECRET`。Compose 仅注入编排文件中声明的环境变量，其余设置可以直接修改挂载的 TOML。

- 默认使用上海时区，零点分别采集图片和一言。启动时检查当天数据，缺失则补抓。词霸凌晨未更新时，在 00:10、00:30 检查并重试。
- 图片优先 UHD，然后尝试 1920×1080 和原始地址。每次下载校验 JPEG、文件大小、尺寸和 SHA-256。已保存且哈希一致的图片不会重复下载。
- 任务锁按日期和任务名称隔离。开启锁时，Redis 失联会阻止本轮任务执行。恢复后可用 `make reload` 触发启动补抓。登录验证仍可使用 MySQL。
- 每天 00:30 分批清理过期验证码、会话及超出保留时间的请求和任务日志。默认日志保留 30 天。

## 高德天气推送

在高德开放平台申请支持[天气查询](https://lbs.amap.com/api/webservice/guide/api/weatherinfo)和[地理编码](https://lbs.amap.com/api/webservice/guide/api/georegeo)的 Web 服务 Key。Compose 用户在本地 `.env` 添加 `APP_WEATHER_AMAP_KEY` 后执行 `make deploy`。本地直接运行时导出同名环境变量。未配置时跳过天气任务，订阅返回 HTTP 503。关闭自动迁移的环境先执行[需求文档第 5.3 节](后端服务需求文档.md)中的天气建表 SQL。

**同一套 Redis 前缀下，所有连接共享一个地区。** 新连接可用 `address` 传地区名称或六位行政区编码，省略或留空会选中北京市。选中其他地区后，已连接的客户端也会收到新地区的天气。断开不会切回原地区。不要把详细住址放入 URL，反向代理的访问日志也应屏蔽查询串。

[天气页面示例](examples/weather.html) 可直接用浏览器打开预览布局，此时使用标明的示例数据。要查看实际推送，请将页面交给与 API 同源的静态站点托管，Go 服务不提供静态页面。页面通过 HTTP(S) 加载时只显示 WebSocket 数据。

同源网页可在浏览器控制台运行以下示例。连接成功即收到首条消息，之后无需轮询。切换地区时先关闭旧连接，再用新地址重连。

```js
function subscribeWeather(address = '') {
  const url = new URL('/api/v1/weather/ws', location.href)
  url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
  if (address) url.searchParams.set('address', address)
  const socket = new WebSocket(url)
  socket.onmessage = ({ data }) => {
    const result = JSON.parse(data)
    if (result.code) return console.error(result.message)
    const w = result.data
    console.log(w.region, w.temperature + '°', w.condition, '最高', w.temp_max, '最低', w.temp_min, w.daily)
  }
  return socket
}
const weather = subscribeWeather('上海市')
// 离开页面时调用 weather.close()
```

- 本地默认入口为 `ws://localhost:8080/api/v1/weather/ws`。生产使用 WSS，代理须转发 HTTP/1.1 的 Upgrade 和 Connection 头，空闲超时建议至少 60 秒。跨域网页在 `server.allowed_origins` 配置可信来源。重载会断开连接，前端应在断线后退避重连。
- 默认每个 IP 每小时最多握手 120 次。启动补抓和每小时第 0、10、20、30、40、50 分钟只采集当前地区。每轮调用实况与预报各一次，持续采集一天约 288 次天气调用，地址解析、切换和重试另计。
- 采集成功后，后端在写入最新天气时同时向 `codex:weather:updated` 发布通知。各工作进程收到通知立即回读 Redis，通过 WebSocket 主动更新页面。Redis 订阅恢复时同步最新值。使用 Redis ACL 时需允许对应频道的发布和订阅。
- MySQL 的 `codex_weather` 保留每个地区每个十分钟窗口的一条历史记录。Redis 的 `codex:weather:current` 只保存当前地区最新一条，切换时整体覆盖。排查新鲜度请同时查看 `report_time` 和 `crawled_at`。任务失败可查 `codex_job_run_log` 中 `name='weather'` 的记录。

## 接口验证

```sh
base=http://localhost:8080/api/v1
curl -i "$base/images?page=1&page_size=20"
curl -i "$base/daily-quotes?fallback_latest=true"
curl -i "$base/images/1"
curl -fL "$base/images/1/download" -o bing.jpg
```

将示例中的 `1` 替换为列表实际返回的图片 ID。采集在后台执行，首次启动时列表可能暂时为空。使用 `only_downloaded=false` 可查看待处理和失败记录。本地文件缺失时下载接口返回 302 跳转到 UHD 地址。正常下载支持 Range、ETag 和 If-Modified-Since。

| 方法与路径 | 访问要求 | 测试 |
| --- | --- | --- |
| POST `/auth/email-codes` | 公开，JSON 包含 email | TestEmailCodes |
| POST `/auth/login` | 公开，JSON 包含 email 和六位字符串 code | TestLoginFallbackAndReturningUser |
| POST `/auth/logout` | Bearer | TestLogout |
| GET `/images` | 可选 Bearer | TestImages |
| GET `/images/{id}` | 可选 Bearer | TestImageDetail |
| GET `/images/{id}/download` | 默认公开，可配置 | TestDownload |
| PUT `/images/{id}/like` | Bearer | TestPutLike |
| DELETE `/images/{id}/like` | Bearer | TestDeleteLike |
| GET `/daily-quotes` | 公开 | TestDailyQuotes |
| WebSocket `/weather/ws` | 公开，按 IP 限制握手频率 | TestWeatherWebSocket、TestWeatherWebSocketValidation |

登录返回 `data.access_token`，受保护的接口使用 `Authorization: Bearer <access_token>`。同一邮箱默认每 60 秒允许发一次，验证码 5 分钟过期，连续输错 5 次锁定。请求的 `X-Request-Id` 与 JSON 响应及请求日志中的 `request_id` 一致。

## 重载、停止和诊断

- `make reload` 发送 SIGHUP。父进程将现有监听描述符传给新工作进程，收到就绪信号后让旧进程排空。新进程启动失败时保留旧进程。SIGUSR2 同样支持重载。
- 修改挂载的 TOML 后可重载。变更监听地址、镜像或容器环境变量时重新执行 `make deploy`。单实例重建容器会中断服务。
- `docker compose stop` 发送 SIGTERM 并保留数据。默认应用排空预算 30 秒，Compose 宽限 45 秒。调大前者时请同步调整后者。
- 诊断采集和请求日志可执行以下只读查询。HTTP 请求日志默认每 3 秒或每满 200 条批量入库。

```sh
docker compose exec mysql sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql -ucodex app -e "SELECT name,status,started_at,error_msg FROM codex_job_run_log ORDER BY id DESC LIMIT 10"'
docker compose exec mysql sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql -ucodex app -e "SELECT request_id,path,status_code,latency_ms FROM codex_request_log ORDER BY id DESC LIMIT 10"'
```

## 本地开发

```sh
make lint
make test
make build
```

测试需要 Go 1.27 和支持 CGO 的 C 编译器，使用内存 SQLite、模拟缓存、邮件和 HTTP 传输层。生产二进制关闭 CGO。直接执行 `make run` 前需提供本地 MySQL、Redis，并将密钥导出为进程环境变量。应用不会自行读取 Compose 的 `.env` 文件。

如果当前工作区使用独立 Git 目录 `.git-local`，可用 `git --git-dir=.git-local status` 检查。在允许写入 `.git` 的环境执行一次 `make git-init`，即可恢复标准 Git 目录布局。
