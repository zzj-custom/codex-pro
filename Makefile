# 由当前 go 命令自动选择标准库，避免 shell 遗留 GOROOT 引用旧补丁版本。
unexport GOROOT
.PHONY: build run test lint init-env deploy reload git-init
build:
	go build -o bin/server ./cmd/server

run: build
	./bin/server -config configs/config.dev.toml

test:
	go test -race ./...

lint:
	go vet ./...
	test -z "$$(gofmt -l cmd internal)"

# 若已有 .env，保留原有凭据。数据库初始化后不能通过替换密码文件来重置账号。
init-env:
	@set -eu; if [ ! -e .env ]; then \
	  umask 077; set -C; \
	  for key in MYSQL_ROOT_PASSWORD APP_MYSQL_PASSWORD APP_REDIS_PASSWORD APP_JWT_SECRET; do \
	    value=$$(openssl rand -hex 32); printf '%s=%s\n' "$$key" "$$value"; \
	  done > .env; \
	  printf 'APP_SMTP_USERNAME=\nAPP_SMTP_PASSWORD=\n' >> .env; \
	fi

deploy: init-env
	docker compose up -d --build --wait

reload:
	docker compose kill -s SIGHUP app

git-init:
	@set -e; if [ -d .git-local ] && [ ! -e .git ]; then \
	  mv .git-local .git; \
	  git config --local --unset core.worktree; \
	elif [ ! -e .git ]; then git init -b main; fi
