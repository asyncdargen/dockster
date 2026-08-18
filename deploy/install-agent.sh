#!/bin/sh
# Установка узла-агента Dockster на чистую машину: docker, образ, контейнер.
# В конце печатает адрес и токен — их достаточно вставить в панель.
#
#   curl -fsSL https://raw.githubusercontent.com/asyncdargen/dockster/main/deploy/install-agent.sh | sh
#
# Переменные (все необязательные):
#   DOCKSTER_AGENT_TOKEN  секрет узла; по умолчанию генерируется
#   DOCKSTER_IMAGE        образ (по умолчанию ghcr.io/asyncdargen/dockster:latest)
#   DOCKSTER_PORT         порт агента на хосте (по умолчанию 8081)
#   DOCKSTER_DATA_DIR     каталог данных (по умолчанию /opt/dockster/data)
#   DOCKSTER_NETWORK      общая docker-сеть (по умолчанию dockster_shared)
set -e

IMAGE="${DOCKSTER_IMAGE:-ghcr.io/asyncdargen/dockster:latest}"
PORT="${DOCKSTER_PORT:-8081}"
DATA="${DOCKSTER_DATA_DIR:-/opt/dockster/data}"
NET="${DOCKSTER_NETWORK:-dockster_shared}"
NAME="${DOCKSTER_CONTAINER:-dockster-agent}"
TOKEN="${DOCKSTER_AGENT_TOKEN:-}"

say() { printf '\n\033[1m%s\033[0m\n' "$1"; }

[ "$(id -u)" = "0" ] || { echo "Нужны права root: запустите через sudo."; exit 1; }

if [ -z "$TOKEN" ]; then
  TOKEN=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
fi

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
# Путь внутри контейнера обязан совпадать с путём на хосте: иначе относительные
# bind-mount'ы стеков не разрешатся докер-демоном.
mkdir -p "$DATA"
docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
echo "данные: $DATA, сеть: $NET"

say "3/5 Образ $IMAGE"
docker pull "$IMAGE"

say "4/5 Контейнер агента"
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --name "$NAME" --restart unless-stopped \
  -e DOCKSTER_ROLE=agent \
  -e DOCKSTER_AGENT_TOKEN="$TOKEN" \
  -e DOCKSTER_DATA="$DATA" \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$DATA:$DATA" \
  --network "$NET" \
  -p "$PORT:8080" \
  "$IMAGE" >/dev/null

say "5/5 Проверка"
i=0
while [ $i -lt 30 ]; do
  if wget -qO- "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1 ||
     curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then
    break
  fi
  i=$((i+1)); sleep 1
done
[ $i -lt 30 ] || { echo "агент не ответил за 30 секунд, смотрите: docker logs $NAME"; exit 1; }

ADDR=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null || true)
[ -n "$ADDR" ] || ADDR=$(hostname -I 2>/dev/null | awk '{print $1}')
[ -n "$ADDR" ] || ADDR=$(hostname)

cat <<EOF

======================================================
 Узел готов. Вставьте это в панель Dockster:

   Адрес:  http://$ADDR:$PORT
   Токен:  $TOKEN

 Логи:  docker logs -f $NAME
======================================================
EOF
