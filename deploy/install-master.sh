#!/bin/sh
# Установка мастера Dockster на чистую машину: docker, образ, контейнер с панелью.
#
#   curl -fsSL https://raw.githubusercontent.com/asyncdargen/dockster/main/deploy/install-master.sh | sh
#
# Переменные (все необязательные):
#   DOCKSTER_IMAGE      образ (по умолчанию ghcr.io/asyncdargen/dockster:latest)
#   DOCKSTER_PORT       публикация панели (по умолчанию 8090; за прокси
#                       ставьте 127.0.0.1:8090)
#   DOCKSTER_DATA_DIR   каталог данных (по умолчанию /opt/dockster/data)
#   DOCKSTER_NETWORK    общая docker-сеть (по умолчанию dockster_shared)
#   GHCR_USER/GHCR_TOKEN  вход в реестр — нужен, пока пакет с образом приватный
set -e

IMAGE="${DOCKSTER_IMAGE:-ghcr.io/asyncdargen/dockster:latest}"
PORT="${DOCKSTER_PORT:-8090}"
DATA="${DOCKSTER_DATA_DIR:-/opt/dockster/data}"
NET="${DOCKSTER_NETWORK:-dockster_shared}"
NAME="${DOCKSTER_CONTAINER:-dockster}"

say() { printf '\n\033[1m%s\033[0m\n' "$1"; }

[ "$(id -u)" = "0" ] || { echo "Нужны права root: запустите через sudo."; exit 1; }

say "1/5 Docker"
if command -v docker >/dev/null 2>&1; then
  echo "уже установлен: $(docker --version)"
else
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL https://get.docker.com | sh
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- https://get.docker.com | sh
  else
    echo "нет ни curl, ни wget — поставьте любой из них и повторите"; exit 1
  fi
fi
systemctl enable --now docker >/dev/null 2>&1 || service docker start >/dev/null 2>&1 || true
docker info >/dev/null 2>&1 || { echo "docker не отвечает"; exit 1; }

say "2/5 Каталог данных и сеть"
# Путь внутри контейнера обязан совпадать с путём на хосте — иначе стеки
# с относительными bind-mount'ами не поднимутся.
mkdir -p "$DATA"
docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
echo "данные: $DATA, сеть: $NET"

say "3/5 Образ $IMAGE"
# Приватный пакет отдаётся только после входа; публичный тянется и без него.
if [ -n "${GHCR_TOKEN:-}" ]; then
  echo "$GHCR_TOKEN" | docker login ghcr.io -u "${GHCR_USER:-asyncdargen}" --password-stdin >/dev/null
fi
docker pull "$IMAGE" || {
  echo "образ не скачался. Если пакет приватный, повторите с GHCR_USER=<логин> GHCR_TOKEN=<PAT>"
  exit 1
}

say "4/5 Контейнер панели"
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --name "$NAME" --restart unless-stopped \
  -e DOCKSTER_DATA="$DATA" \
  -e "TZ=${TZ:-Europe/Moscow}" \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$DATA:$DATA" \
  --network "$NET" \
  -p "$PORT:8080" \
  "$IMAGE" >/dev/null

say "5/5 Проверка"
CHECK="${PORT##*:}"
i=0
while [ $i -lt 30 ]; do
  if wget -qO- "http://127.0.0.1:$CHECK/healthz" >/dev/null 2>&1 ||
     curl -fsS "http://127.0.0.1:$CHECK/healthz" >/dev/null 2>&1; then
    break
  fi
  i=$((i+1)); sleep 1
done
[ $i -lt 30 ] || { echo "панель не ответила за 30 секунд, смотрите: docker logs $NAME"; exit 1; }

ADDR=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || true)
[ -n "$ADDR" ] || ADDR=$(hostname -I 2>/dev/null | awk '{print $1}')
[ -n "$ADDR" ] || ADDR=$(hostname)

cat <<EOF

======================================================
 Панель поднята: http://$ADDR:$CHECK
 Учётная запись администратора заводится при первом входе.

 Логи:  docker logs -f $NAME
======================================================
EOF
