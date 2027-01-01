# 双项目协作说明

## 服务独立性

codex-pro 与 codex-base 独立构建、启动、重载和停止，任一方离线不得阻塞另一方就绪或使其健康检查失败。两者只通过版本化 gRPC 异步通信。禁止互相拉起进程、读取对方配置、共享数据库或文件、通过 HTTP 或消息中间件旁路通信。需要业务结果的前端请求在截止时间内等待对应回执，失联时返回 503，恢复连接后不得自动重放写操作。

## 开发入口

以下约束按项目分工适用。codex-pro 只持有 HTTP、WebSocket、gRPC 客户端和异步队列。全部采集、数据访问、业务事务和 gRPC 服务在同级 codex-base。每个仓库独立构建部署，仅共享版本化 gRPC 协议。以下涉及数据库、任务和采集的约束归属 codex-base。

先阅读 [后端服务需求文档](后端服务需求文档.md) 和 [运行说明](README.md)。业务配置统一使用 TOML。Docker Compose 的编排文件保留 YAML 格式。代码中的关键流程、并发约束和异常处理使用中文注释，解释为什么需要这些约束。

- Go 1.27，入口位于 `cmd/server`。父进程持有监听描述符，工作进程初始化依赖并处理 HTTP 请求。
- 路由统一在 `internal/router/router.go` 注册。控制器解析输入和生成响应，`internal/application` 编排用例，`internal/domain` 定义不变量，数据库和 Redis 只在 base 的 `internal/repository` 访问。
- base 的 `internal/crawler` 管理上游协议和图片文件。`internal/job` 负责定时调度、启动补抓、分布式锁和执行记录。
- 改动配置时同步修改 `internal/config/types.go`、`configs/config.toml`、校验逻辑和文档。环境差异写入 `config.dev.toml` 或 `config.prod.toml`，避免复制整套配置。
- base 只使用 `app` 库和 `codex_` 表前缀。新增实体须声明表名并登记到 `model.Migrate`。生产变更需考虑现有数据和新旧进程共存期间的兼容性。

## 不可破坏的行为

1. 禁止提交 `.env`、凭据、二进制、下载图片或运行日志。禁止写入验证码明文、完整邮箱、授权头和 JWT 到日志。新增日志字段时先检查敏感信息。
2. 验证码消费与创建账号和会话必须在同一个数据库事务内完成。输入错误和锁定必须真正提交。Redis 失效时仍要检查数据库，登出后旧令牌不能恢复。
3. 点赞和取消点赞只有在关系实际发生变化时才能更新计数。图片元数据更新必须保留点赞和下载计数。
4. 文件路径相对 `os.Root` 解析，临时文件必须在同一目录校验后原子改名。下载使用流式响应，禁止将二进制加入请求日志。
5. 外部操作传递 `context.Context`，为网络和数据库操作设置时间上限。后台任务必须有明确的退出路径。先停任务和 HTTP，再排空计数与日志，最后释放依赖。

## 构建与部署

产物全部写入 `build/`。Compose 每项目只含自身 Go 服务。MySQL、Redis、Kafka、图片目录与日志收集在项目之外。测试和测试夹具只保留在本机。不得使用相邻仓库的 Go 包或构建上下文。

## 验证方式

- 新增或修改接口必须在 `internal/router` 增加独立测试，至少验证成功、参数错误、权限和相关幂等行为。测试通过真实 Gin 路由发请求，使用独立 SQLite 内存库及可替换的邮件和缓存实现。
- 采集测试位于 `internal/job/scheduler_test.go`，使用内存 HTTP Transport，禁止测试向真实用户发邮件或依赖第三方在线状态。
- 提交前执行 `gofmt -w cmd internal`、`make lint`、`make test`、`make build`。编排变更另执行 `make init-env` 和 `docker compose config --quiet`。
- 数据库并发、容器信号和线上接口延迟需要在隔离的 MySQL、Redis 和 Docker 环境复验。SQLite 的单连接测试不能证明 InnoDB 行锁行为。
- 保留用户已有修改和数据卷。不要将 `docker compose down -v` 作为常规重启操作。

## 天气订阅与采集

- 前端通过 `/api/v1/weather/ws?address=上海市` 订阅。所有连接共享一个当前地区，新连接未传地址时选择北京市（`110000`）。只有握手并成功取得天气后才能切换地区。旧连接跟随切换，不能各自触发定时采集。
- 高德 Web 服务 Key 通过 `APP_WEATHER_AMAP_KEY` 注入。不得记录 Key、含查询串的上游 URL、原始地址或 WebSocket 消息正文。测试只能使用模拟上游。
- `internal/crawler/amap.go` 负责地址解析和高德实况、预报合并。按北京时间匹配当日预报，取日夜温度的较高、较低值。采集时间和高德发布时间必须分开。
- 每十分钟只更新当前地区。首次订阅、切换、启动补抓和定时任务都使用 `codex:lock:weather`。先按 `(adcode, slot)` 唯一键写入 `codex_weather`，再核验锁所有者并整体覆盖 `codex:weather:current`。禁止按地区累积 Redis 天气记录，失败时保留原值。
- 天气键覆盖与 `codex:weather:updated` 频道通知须在同一 Lua 脚本中执行。每个工作进程共享一个 Redis 订阅，收到通知即回读并主动推送。注册和重连时同步最新值，按地区及采集时间去重。禁止定时轮询天气键。关停时取消订阅并等待升级连接退出后再关闭请求日志队列。用真实 Gin WebSocket 测试验证首帧、切换、持续推送和退出，用模拟时钟验证定时任务。


## 新闻

以 [前端查询](docs/新闻查询接口.md) 与 [base 采集方案](../codex-base/docs/极速新闻采集与Kafka方案.md) 为准。只使用极速数据头条频道，旧网页抓取取消。北京时间每整点取三页，每页 40 条。新闻独立锁和完成标记。生产要求同步 RequireAll，消费使用 Generation 限定分区归属，落库、确认业务重复或死信获确认后才能提交下一位点。禁止记录消息载荷、AppKey 和正文。测试与辅助包只留本地。
