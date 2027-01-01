# codex-pro · 前端接口服务

**独立部署 · DDD · 2026-12-31 · Go 1.27。** 前端继续使用 `/api/v1`。本项目负责 HTTP、WebSocket 和 gRPC 客户端，所有业务数据经内网 gRPC 取得。数据服务 [codex-base](../codex-base/README.md) 负责采集、邮件、认证、数据存取与 gRPC 服务。

![两个项目的系统架构](docs/系统架构图.svg)

| 阅读目标 | 入口 |
| --- | --- |
| 了解十三个入口、服务边界和验收指标 | [后端服务需求文档](后端服务需求文档.md) |
| 确定调用链、超时、并发、部署和关停顺序 | [方案设计](docs/方案设计.md) · [项目流程图](docs/项目流程图.svg) |
| 对接十二个 HTTP 接口和一个 WebSocket | [前端开发接口文档](docs/前端开发接口文档.md) |
| 新闻摘要与详情 | [新闻查询接口](docs/新闻查询接口.md) · [base 采集与 Kafka](../codex-base/docs/极速新闻采集与Kafka方案.md) · [新闻流程图](../codex-base/docs/新闻采集与消费流程图.svg) |
| 检查跨项目兼容性与上线顺序 | [迁移与联调验收](docs/迁移与联调验收.md) |
| 核对内部报文、错误和流协议 | [base 的 gRPC 开发接口文档](../codex-base/docs/gRPC开发接口文档.md) |

## 项目边界

入口在 `cmd/server`。`internal/router` 集中注册 13 个入口，`handler` 和 `middleware` 处理 HTTP、WebSocket 与访问控制。`domain` 维护输入、下载长度和订阅去重规则。`application` 维护 gRPC 调用端口、流和队列的生命周期。`rpc` 实现拨号、元数据、超时及错误适配。网关不持有数据库连接、JWT 签名密钥、Kafka 凭据、上游密钥或图片目录。

从 [P01 发码](后端服务需求文档.md#p01) 到 [P13 新闻详情](后端服务需求文档.md#p13) 每项均有业务流程图。下载结束与计数见 [P06](后端服务需求文档.md#p06)，天气重连见 [P10](后端服务需求文档.md#p10)。

## 独立构建

在本仓库根目录使用 Go 1.27。跨项目文档链接按同级目录编写，编译、镜像和启动均不读取另一份源码。`api/base.proto` 由 base 维护，两端各保存同一版本的契约及生成代码。普通构建无需 protoc。修改契约时先保证字段号、类型和旧客户端兼容，同步两份 proto，在各仓库安装 protoc 与 Go 插件后执行 `make proto`，先发布兼容服务端再升级客户端。

```sh
make lint
make test
make build
make init-env
docker compose config --quiet
make containers
```

| 命令 | 效果 |
| --- | --- |
| `make build` | 本机程序 `build/codex-pro`，从仓库根运行以读取 configs |
| `make package` | 静态 Linux 程序 `build/linux/server` 与系统信任库 `build/linux/ca.crt`，由宿主机编译，跨架构可传 `ARCH=amd64` 并选用对应 Docker 平台 |
| `make init-env` | 仅在缺失时创建本服务的 .env 和 certs 目录，既有配置保留 |
| `make containers` | 打包后只构建本项目镜像，构建上下文排除测试、开发配置和私钥 |
| `make deploy` | 构建并单独启动本服务，执行前完成下方配置并确认端口可用 |

`build/` 可重新生成。运行日志按 slog 默认等级记录。INFO 及以上以 JSON 行追加到 `build/logs/codex-pro.log`，WARN 和 ERROR 同时写入标准错误流，DEBUG 默认关闭。父子进程和换代共享本服务日志，按 pid、request_id、source 和时间定位。Compose 仅挂载本项目的日志子目录，部署时保证可写，按磁盘容量在宿主机安排轮转。测试、夹具、编译产物、私有配置及密钥均排除在 Git 之外。`make test` 使用竞态检测，需要本机 C 工具链。仅克隆公开源码不会得到本地测试用例。

## 配置与运行

配置按 `configs/config.toml`、环境差异文件、仅开发环境的 `configs/config.local.toml` 和进程环境变量覆盖。直接运行默认 `APP_ENV=dev`，只允许回环明文。`.env` 由 Compose 读取，本机二进制需显式注入环境变量。生产使用 `APP_ENV=prod` 与双向 TLS。只将受信 CA 的公钥证书 `certs/ca.crt`、本服务的 `certs/codex-pro.crt` 和 `certs/codex-pro.key` 放入只读挂载目录。私钥限制为 0600，签发私钥留在外部。服务端证书 DNS SAN 为 `codex-base`，客户端证书 DNS SAN 为 `codex-pro`，分别具备对应服务端和客户端用途。

| 环境项 | 约定 |
| --- | --- |
| `APP_GRPC_ADDRESS` | gRPC 业务目标地址，启动时无需可达，例如 `base.internal.example:9090`。本地开发默认 `127.0.0.1:9090`，Compose 示例指向宿主机网关 |
| `PRO_BIND_IP`、`PRO_HTTP_PORT` | 宿主机默认 `127.0.0.1:8080`，容器监听 8080。前置代理终止 HTTPS 并转发 WebSocket 升级头 |
| `APP_ALLOWED_ORIGINS` | 逗号分隔的完整可信 Origin，带 Origin 的请求必须命中。可信代理网段写入生产 TOML 的 `server.trusted_proxies` |
| `APP_DOWNLOAD_REQUIRES_LOGIN` | 默认 false，任一端要求鉴权时须传 Bearer |

网关只使用三个配置段。`[server]` 管理 HTTP 监听、读写、限流和排空。`[grpc]` 管理连接、退避、并发和各类回执超时。`[queue]` 管理下载计数与访问日志容量、刷新频率和排空时间。公共值见 [config.toml](configs/config.toml)，Compose 仅传递已设置的外部覆盖值。

新闻摘要、分页详情和单篇详情均支持匿名查询。移除本机旧配置中的 `[news]` 和 `[request_log]` 段。所有业务请求继续异步记录脱敏审计，健康探针除外。

**启动顺序任意。** 两份 Compose 各自运行。pro 只检查本地配置和传输凭据，启动、重载及探针均不连接 base。首次业务调用才建立 gRPC 连接。跨机部署时为 base 选择允许网关访问的私网地址。

一元请求异步提交，HTTP 在原有时限内等待对应结果。下载和天气使用 gRPC 服务端流，计数与日志经本地有界队列异步提交。base 离线时需要业务结果的请求返回 503，连接恢复后新请求自动可用。断线期间未确认的计数和日志可能丢失，禁止自动重放写请求。

Compose 每 30 秒在容器内执行一次 `/app/server health`。该命令按 `server.address` 的端口从回环地址请求 `GET /healthz`，总超时 4 秒。工作进程正常响应 200，关停中响应 503。探针只检查网关，不计入业务限流和访问日志。监听地址需包含回环接口，前置代理请勿对外转发此路径。

```sh
make deploy
docker compose ps
docker compose exec codex-pro /app/server health
docker compose logs --tail=50 codex-pro
```

从本项目根目录执行 `./build/codex-pro`，或进入 `build/` 执行 `./codex-pro`。两种方式均从本项目根目录读取配置和证书。用本地测试夹具跨进程验证时，设置 `CODEX_TEST_BASE` 为 base 测试程序的绝对路径再执行 `make test`。没有此变量时跳过需要对端的用例，保留独立边界测试。需要验证双向 TLS 时，同时指定测试证书的绝对目录，服务端使用 CODEX_TEST_SERVER_CERTS，客户端使用 CODEX_TEST_CLIENT_CERTS。

## 换代与回退

`SIGHUP` 或 `SIGUSR2` 触发同端口换代，新进程就绪后才停止旧进程。`SIGTERM` 或 `SIGINT` 触发排空，父进程最多等待 80 秒，容器宽限 90 秒。配置或镜像变更用本项目的 Compose 重新创建实例。回退使用上一版兼容镜像和原配置，不删除外部数据。两端可单独停机。计划同时维护时，先排空网关可减少计数和日志丢失。
