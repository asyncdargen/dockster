#!/usr/bin/env bash
# Локальная сборка образа и публикация в GitHub Container Registry.
# Быстрее, чем ждать workflow: фронтенд и Go собираются на вашей машине нативно,
# под чужую архитектуру бинарь просто кросс-компилируется.
#
#   ./deploy/push-image.sh              # тег latest
#   ./deploy/push-image.sh v1.2.0       # тег v1.2.0 и latest
#   PLATFORMS=linux/amd64 ./deploy/push-image.sh
#
# Перед первым запуском:
#   echo <GITHUB_PAT> | docker login ghcr.io -u <ваш-логин> --password-stdin
# Токен нужен с правами write:packages (и read:packages).
set -euo pipefail

cd "$(dirname "$0")/.."

IMAGE="${DOCKSTER_IMAGE:-ghcr.io/asyncdargen/dockster}"
TAG="${1:-latest}"
PLATFORMS="${PLATFORMS:-linux/amd64,linux/arm64}"
VERSION="${VERSION:-$TAG}"
BUILDER="${BUILDER:-dockster}"

command -v docker >/dev/null 2>&1 || { echo "docker не найден"; exit 1; }
docker buildx version >/dev/null 2>&1 || {
  echo "нужен docker buildx (входит в Docker Desktop и современные пакеты docker-ce)"; exit 1
}

# Вход в реестр проверить надёжно нельзя: Docker Desktop держит его в системном
# хранилище, а не в config.json. Поэтому подсказку показываем не вместо сборки,
# а после неудачи — по ней сразу понятно, в чём дело.
login_hint() {
  cat >&2 <<'EOF'

Если push отклонён по правам — войдите в реестр:

  echo <GITHUB_PAT> | docker login ghcr.io -u <ваш-логин> --password-stdin

Токен создаётся в GitHub → Settings → Developer settings → Personal access tokens,
права: write:packages, read:packages. Имя образа должно начинаться с вашего логина
или организации: DOCKSTER_IMAGE=ghcr.io/<владелец>/dockster
EOF
}

# Мультиарх собирается только сборщиком с драйвером docker-container.
if ! docker buildx inspect "$BUILDER" >/dev/null 2>&1; then
  echo "→ Создаём сборщик $BUILDER"
  docker buildx create --name "$BUILDER" --driver docker-container >/dev/null
fi

TAGS="--tag $IMAGE:$TAG"
if [ "$TAG" != "latest" ]; then
  TAGS="$TAGS --tag $IMAGE:latest"
fi

echo "→ Сборка $IMAGE:$TAG для $PLATFORMS"
trap 'login_hint' ERR
# shellcheck disable=SC2086
docker buildx build \
  --builder "$BUILDER" \
  --platform "$PLATFORMS" \
  --build-arg "VERSION=$VERSION" \
  $TAGS \
  --push \
  .

trap - ERR

cat <<EOF

Готово: $IMAGE:$TAG

Обновить узлы кластера:
  docker pull $IMAGE:$TAG && docker restart dockster-agent
Обновить мастер:
  docker pull $IMAGE:$TAG && docker restart dockster
EOF
