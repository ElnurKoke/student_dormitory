# Сборка: go-sqlite3 требует CGO, поэтому нужен C-компилятор из полного образа Go.
FROM golang:1.26-trixie AS build
WORKDIR /src
ENV CGO_ENABLED=1
COPY go.mod go.sum ./
# Без cache mount: Railway требует у них id с ключом сервиса, иначе сборка не проходит.
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY web ./web
RUN go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# Запуск: та же версия glibc, что и при сборке; HTML, CSS и миграции встроены в бинарник.
FROM debian:trixie-slim AS runtime
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system --gid 10001 dormitory \
    && useradd --system --uid 10001 --gid dormitory --home-dir /data --no-create-home dormitory \
    && mkdir -p /data \
    && chown dormitory:dormitory /data \
    && chmod 0700 /data
COPY --from=build /out/server /usr/local/bin/server
USER dormitory:dormitory
WORKDIR /data
ENV HTTP_ADDR=0.0.0.0:8080 \
    DATABASE_PATH=/data/dormitory.db \
    FILES_DIR=/data/files \
    DEV_USERS_FILE=/data/dev-users.txt \
    APP_ENV=development \
    DEV_LOGIN_ENABLED=false
# Без инструкции VOLUME: Railway её запрещает. Том на /data подключается снаружи
# (compose.yaml — dormitory_data, Railway — Volume с mount path /data).
EXPOSE 8080
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=3s --start-period=20s --retries=3 \
    CMD ["curl", "-fsS", "-o", "/dev/null", "http://127.0.0.1:8080/healthz"]
ENTRYPOINT ["/usr/local/bin/server"]
