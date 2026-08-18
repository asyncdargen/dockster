#!/usr/bin/env bash
# Пересборка и перезапуск Dockster на сервере.
# Использование: ./update.sh [каталог с исходниками] [порт]
set -euo pipefail

SRC="${1:-/opt/dockster/src}"
# Слушаем только localhost: наружу отдаёт nginx (deploy/nginx/dockster.conf).
# Передайте "0.0.0.0:8090", если обратного прокси нет.
PORT="${2:-127.0.0.1:8090}"
DATA="${DOCKSTER_DATA_DIR:-/opt/dockster/data}"
NETWORK="${DOCKSTER_SHARED_NETWORK:-dockster_shared}"

echo "→ Сборка образа из $SRC"
docker build -t dockster:latest "$SRC"

echo "→ Проверка общей сети $NETWORK"
docker network inspect "$NETWORK" >/dev/null 2>&1 || docker network create "$NETWORK"

echo "→ Перезапуск контейнера"
docker rm -f dockster >/dev/null 2>&1 || true
mkdir -p "$DATA"
docker run -d --name dockster --restart unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$DATA:$DATA" \
  -e "DOCKSTER_DATA=$DATA" \
  -e "DOCKSTER_SHARED_NETWORK=$NETWORK" \
  -e "TZ=${TZ:-Europe/Moscow}" \
  --network "$NETWORK" \
  -p "$PORT:8080" \
  dockster:latest >/dev/null

sleep 3
docker ps --filter name=dockster --format '{{.Names}} | {{.Status}} | {{.Ports}}'
curl -fsS "http://127.0.0.1:${PORT##*:}/healthz" >/dev/null && echo "→ Готово, слушает $PORT"
