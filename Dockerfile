FROM scratch
WORKDIR /app
COPY build/linux/server /app/server
COPY build/linux/ca.crt /etc/ssl/certs/ca-certificates.crt
COPY configs/config.toml configs/config.prod.toml /app/configs/
ENV APP_ENV=prod
EXPOSE 8080
ENTRYPOINT ["/app/server"]
