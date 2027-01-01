NAME := codex-pro
.PHONY: fmt lint test build package init-env
fmt:
	gofmt -w cmd internal
lint:
	@test -z "$$(gofmt -l cmd internal)"
	go vet ./...
test:
	go test -race -timeout 90s ./...
build:
	go build -trimpath -o build/$(NAME) ./cmd/server

ARCH ?= $(shell go env GOARCH)
CA_FILE ?= $(firstword $(wildcard /etc/ssl/certs/ca-certificates.crt /etc/ssl/cert.pem /etc/pki/tls/certs/ca-bundle.crt))
package:
	mkdir -p build/linux
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -ldflags="-s -w" -o build/linux/server ./cmd/server
	cp "$(CA_FILE)" build/linux/ca.crt
init-env:
	sh deploy/init-env.sh

.PHONY: containers deploy proto
containers: init-env package
	docker compose build
deploy: containers
	docker compose up -d --wait
proto:
	protoc --go_out=paths=source_relative,Mapi/base.proto=pft.local/codex-pro/api:. --go-grpc_out=paths=source_relative,Mapi/base.proto=pft.local/codex-pro/api:. api/base.proto
