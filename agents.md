# 项目协作说明

## 开发入口

先阅读 [后端服务需求文档](后端服务需求文档.md) 和 [运行说明](README.md)。业务配置统一使用 TOML。Docker Compose 的编排文件保留 YAML 格式。代码中的关键流程、并发约束和异常处理使用中文注释，解释为什么需要这些约束。

- Go 1.27，入口位于 `cmd/server`。父进程持有监听描述符，工作进程初始化依赖并处理 HTTP 请求。
- 路由统一在 `internal/router/router.go` 注册。控制器解析输入和生成响应，服务层处理业务逻辑，数据库查询和 Redis 操作集中在 `internal/repository`。
- `internal/crawler` 管理上游协议和图片文件。`internal/job` 负责定时调度、启动补抓、分布式锁和执行记录。
- 改动配置时同步修改 `internal/config/types.go`、`configs/config.toml`、校验逻辑和文档。环境差异写入 `config.dev.toml` 或 `config.prod.toml`，避免复制整套配置。
- 项目只使用 `app` 库和 `codex_` 表前缀。新增实体须声明表名并登记到 `model.Migrate`。生产变更需考虑现有数据和新旧进程共存期间的兼容性。

## 不可破坏的行为

1. 禁止提交 `.env`、凭据、二进制、下载图片或运行日志。禁止写入验证码明文、完整邮箱、授权头和 JWT 到日志。新增日志字段时先检查敏感信息。
2. 验证码消费与创建账号和会话必须在同一个数据库事务内完成。输入错误和锁定必须真正提交。Redis 失效时仍要检查数据库，登出后旧令牌不能恢复。
3. 点赞和取消点赞只有在关系实际发生变化时才能更新计数。图片元数据更新必须保留点赞和下载计数。
4. 文件路径相对 `os.Root` 解析，临时文件必须在同一目录校验后原子改名。下载使用流式响应，禁止将二进制加入请求日志。
5. 外部操作传递 `context.Context`，为网络和数据库操作设置时间上限。后台任务必须有明确的退出路径。先停任务和 HTTP，再排空计数与日志，最后释放依赖。

## 验证方式

- 新增或修改接口必须在 `internal/router` 增加独立测试，至少验证成功、参数错误、权限和相关幂等行为。测试通过真实 Gin 路由发请求，使用独立 SQLite 内存库及可替换的邮件和缓存实现。
- 采集测试位于 `internal/job/scheduler_test.go`，使用内存 HTTP Transport，禁止测试向真实用户发邮件或依赖第三方在线状态。
- 提交前执行 `gofmt -w cmd internal`、`make lint`、`make test`、`make build`。编排变更另执行 `make init-env` 和 `docker compose config --quiet`。
- 数据库并发、容器信号和线上接口延迟需要在隔离的 MySQL、Redis 和 Docker 环境复验。SQLite 的单连接测试不能证明 InnoDB 行锁行为。
- 保留用户已有修改和数据卷。不要将 `docker compose down -v` 作为常规重启操作。
