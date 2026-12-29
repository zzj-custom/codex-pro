# 编译阶段只复制构建所需文件，依赖层可在业务代码变化后复用。
FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 codex && adduser -S -D -u 10001 -G codex codex \
    && mkdir -p /app/storage/images /app/logs && chown -R codex:codex /app
WORKDIR /app
COPY --from=builder /out/server /app/server
COPY configs/ /app/configs/
USER codex
EXPOSE 8080
STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/server"]
CMD ["-config", "/app/configs/config.prod.toml"]
