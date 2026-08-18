# Сборочные стадии идут на архитектуре машины, где запущен docker build, а не целевой:
# фронтенд от архитектуры не зависит вовсе, а Go с CGO_ENABLED=0 кросс-компилируется
# сам. Эмуляция через QEMU замедлила бы сборку под чужую платформу в разы.

# --- сборка фронтенда -------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json* ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# --- сборка бинарника -------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG VERSION=1.0.0
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
# Фронтенд вшивается в бинарь, поэтому кладём его до компиляции.
COPY --from=web /web/dist/ ./cmd/dockster/webdist/
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w -X github.com/dargen/dockster/internal/config.Version=${VERSION}" \
    -o /out/dockster ./cmd/dockster

# --- рабочий образ ----------------------------------------------------------
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata iptables iptables-legacy util-linux docker-cli docker-cli-compose \
    && adduser -D -u 1000 dockster
COPY --from=build /out/dockster /usr/local/bin/dockster

ENV DOCKSTER_LISTEN=:8080 \
    DOCKSTER_DATA=/data \
    DOCKSTER_SHARED_NETWORK=dockster_shared

EXPOSE 8080
# Контейнер работает от root: нужен доступ к docker.sock хоста.
# Порт берём из DOCKSTER_LISTEN: агент часто слушает не 8080, и жёсткий порт
# держал бы контейнер в состоянии unhealthy при живом сервисе.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s \
    CMD wget -qO- "http://127.0.0.1:${DOCKSTER_LISTEN##*:}/healthz" >/dev/null 2>&1 || exit 1
ENTRYPOINT ["/usr/local/bin/dockster"]
