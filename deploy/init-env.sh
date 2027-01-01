#!/bin/sh
# 只初始化本服务的部署环境，证书由外部 CA 签发。
set -eu
umask 077
set -C
mkdir -p certs build/logs
if [ ! -e .env ]; then
    printf '%s\n' '# 仅在需要覆盖 configs/config.prod.toml 时填写环境变量。' > .env
fi
