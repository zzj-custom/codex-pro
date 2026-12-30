# 编译阶段只复制构建所需文件，依赖层可在业务代码变化后复用。
FROM golang:1.27-alpine AS builder
WORKDIR /src
# Docker 构建不会继承宿主机的 go env。用竖线分隔代理，TLS 超时也会切换到下一站。
# ARG 只在构建阶段生效，保留 Go 默认的校验和数据库和 go.sum 校验。
ARG GOPROXY="https://goproxy.cn|https://proxy.golang.org"
COPY go.mod go.sum ./
# 两个步骤挂载同一个模块缓存，中断后可以复用已经下载的模块。
RUN --mount=type=cache,target=/go/pkg/mod go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

FROM alpine:3.23 AS runtime
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 codex && adduser -S -D -u 10001 -G codex codex \
    && mkdir -p /app/storage/images /app/logs && chown -R codex:codex /app
WORKDIR /app
COPY configs/ /app/configs/
USER codex
EXPOSE 8080
STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/server"]
CMD ["-config", "/app/configs/config.prod.toml"]

# 容器无法访问 Go 代理时，可由 make deploy-local 在宿主机交叉编译。
# BuildKit 只执行当前目标依赖的阶段，prebuilt 不依赖 builder。
FROM runtime AS prebuilt
ARG TARGETARCH
COPY --chmod=0555 bin/server-linux-${TARGETARCH} /app/server

# 默认构建仍在 Go 镜像中进行，不要求宿主机安装 Go。
FROM runtime AS app
COPY --from=builder /out/server /app/server
