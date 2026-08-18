# Dockster API v1

Базовый префикс: `/api`. Все ответы — JSON. Аутентификация — cookie-сессия (`dockster_session`, HttpOnly).
Ошибки: HTTP-код + `{"error": "текст"}`.

Все `POST/PUT/DELETE` требуют заголовок `X-Requested-With: XMLHttpRequest` (защита от CSRF) — фронт шлёт его всегда.

---

## Auth

| Метод | Путь | Тело | Ответ |
|---|---|---|---|
| GET | `/api/auth/state` | — | `{"setup_required": bool, "authenticated": bool, "username": string}` |
| POST | `/api/auth/setup` | `{"username","password"}` | `{"ok":true}` — работает только если пользователей нет |
| POST | `/api/auth/login` | `{"username","password"}` | `{"ok":true,"username"}` |
| POST | `/api/auth/logout` | — | `{"ok":true}` |
| POST | `/api/auth/password` | `{"old_password","new_password"}` | `{"ok":true}` |

---

## Spaces (пространства)

```jsonc
Space {
  "id": 1,
  "name": "Production",
  "slug": "production",
  "description": "",
  "env": [{"key":"TZ","value":"Europe/Moscow","secret":false}],
  "networks": ["dockster_shared", "dockster_production"],   // имена docker-сетей
  "attach_networks": true,        // автоматически подключать сервисы стеков к этим сетям
  "created_at": "RFC3339",
  "updated_at": "RFC3339",
  "stacks_count": 3,              // только в списке
  "running": 5, "total": 7        // агрегированный статус контейнеров
}
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/spaces` | список |
| POST | `/api/spaces` | создать. `{"name","description","env","networks","attach_networks","create_network":true}` — при `create_network` создаётся сеть `dockster_<slug>` |
| GET | `/api/spaces/{id}` | детали |
| PUT | `/api/spaces/{id}` | обновить |
| DELETE | `/api/spaces/{id}` | удалить (`?purge=1` — снести стеки и контейнеры) |

---

## Stacks (compose-проекты)

```jsonc
Stack {
  "id": 10,
  "space_id": 1,
  "space_slug": "production",
  "name": "Web app",
  "slug": "web-app",
  "project": "production-web-app",     // имя compose-проекта
  "compose": "services:\n  web:\n    image: nginx",
  "env": [{"key":"PORT","value":"8080","secret":false}],
  "auto_update": false,                 // авто-обновление образов по расписанию
  "status": "running|partial|stopped|error|unknown",
  "services": ["web","db"],             // распарсенные имена сервисов
  "running": 2, "total": 2,
  "last_deployed_at": "RFC3339|null",
  "created_at": "RFC3339",
  "updated_at": "RFC3339"
}
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/stacks?space_id=` | список (space_id опционален) |
| POST | `/api/stacks` | `{"space_id","name","compose","env","auto_update"}` |
| GET | `/api/stacks/{id}` | детали |
| PUT | `/api/stacks/{id}` | обновить |
| DELETE | `/api/stacks/{id}` | удалить (`?purge=1` — с `down -v`) |
| POST | `/api/stacks/{id}/validate` | `{"compose": "..."}` → `{"valid":bool,"error":"","services":[...],"rendered":"..."}` |
| GET | `/api/stacks/{id}/rendered` | итоговый compose после инъекции сетей и env → `{"compose":"...","env":"..."}` |
| GET | `/api/stacks/{id}/containers` | контейнеры стека (см. Container) |
| GET | `/api/stacks/{id}/routes` | домены, привязанные к стеку |
| GET | `/api/stacks/{id}/services` | `[{"name","image","ports":[],"has_host_ports":bool,"rolling_capable":bool,"replicas":1,"health":"healthy|unhealthy|none"}]` |

### Действия над стеком

`POST /api/stacks/{id}/actions/{action}` → `{"deployment_id": 42}` (асинхронно, лог смотреть через SSE)

| action | что делает |
|---|---|
| `up` | `compose up -d` |
| `down` | `compose down` |
| `stop` | `compose stop` |
| `start` | `compose start` |
| `restart` | `compose restart` |
| `recreate` | `compose up -d --force-recreate` |
| `pull` | `compose pull` |
| `update` | `pull` + `up -d` (обновление образов) |
| `rolling` | rolling-обновление всех подходящих сервисов |

Тело (опционально): `{"services": ["web"]}` — ограничить набором сервисов.

`POST /api/stacks/{id}/services/{service}/rolling` → `{"deployment_id": 42}` — rolling для одного сервиса.

### Перенос стеков между узлами

| Метод | Путь | Описание |
|---|---|---|
| POST | `/api/stacks/{id}/migrate` | `{"node_id": 2}` → `{"deployment_id": 42}` — перенос одного стека вместе с томами |
| POST | `/api/stacks/migrate/plan` | `{"stack_ids":[1,2],"node_id":2}` → план, ничего не двигая |
| POST | `/api/stacks/migrate` | тот же запрос → 202, переносы запущены последовательно |

```jsonc
MigrationPlan {
  "target_node_id": 2, "target_node": "worker-2",
  "steps": [{
    "stack_id": 7, "stack_name": "Postgres", "space_name": "Продакшн",
    "from_node_id": 0, "from_node": "мастер",
    "depends_on": [],            // стеки из набора, которые едут раньше
    "internal_deps": true,       // внутри стека есть depends_on между сервисами
    "order": 1, "deployment_id": 42
  }],
  "skipped": ["Redis — уже на этом узле"],
  "warnings": []
}
```

Порядок шагов считается сам: если стек ходит к соседу по его сетевому имени
(`<стек>-<сервис>`), сосед переезжает первым. Зависимости внутри стека соблюдает
`docker compose`. Кольцевые зависимости не ошибка — о них приходит предупреждение,
а порядок выбирается произвольно.

Перенос гасит стек на исходном узле, копирует именованные тома, поднимает стек на
целевом и перецепляет домены Cloudflare на туннель нового узла. Тома на исходном
узле остаются резервной копией.

---

## Deployments (история и логи операций)

```jsonc
Deployment {
  "id": 42, "stack_id": 10, "stack_name": "Web app",
  "kind": "update", "status": "running|success|failed",
  "log": "...", "error": "",
  "started_at": "RFC3339", "finished_at": "RFC3339|null",
  "duration_ms": 1234
}
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/deployments?stack_id=&limit=` | история |
| GET | `/api/deployments/{id}` | детали с логом |
| GET | `/api/deployments/{id}/stream` | **SSE**: `event: log` `data: {"line":"..."}`, `event: done` `data: {"status":"success"}` |

---

## Containers

```jsonc
Container {
  "id":"abc123", "name":"production-web-app-web-1", "image":"nginx:latest",
  "image_id":"sha256:...", "service":"web", "project":"production-web-app",
  "state":"running", "status":"Up 2 hours", "health":"healthy|unhealthy|starting|none",
  "created": "RFC3339", "ports":[{"host":8080,"container":80,"proto":"tcp"}],
  "networks":["dockster_shared"], "update_available": false
}
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/containers?stack_id=&all=1` | список |
| GET | `/api/containers/{id}` | детали (+ `inspect`) |
| POST | `/api/containers/{id}/restart\|stop\|start\|kill` | действие |
| DELETE | `/api/containers/{id}` | удалить |
| GET | `/api/containers/{id}/logs?tail=200&follow=1` | **SSE** `event: log` `data: {"line":"...","stream":"stdout"}` |
| GET | `/api/containers/{id}/stats` | **SSE** `data: {"cpu":1.2,"mem":123456,"mem_limit":2147483648,"net_rx":0,"net_tx":0}` |

---

## Networks

```jsonc
Network { "id":"...", "name":"dockster_shared", "driver":"bridge", "scope":"local",
          "subnet":"172.20.0.0/16", "managed": true, "internal": false,
          "containers": 5, "in_use_by": ["production-web-app"] }
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/networks` | список сетей узла; `?node_id=` (0 — узел мастера) |
| POST | `/api/networks` | `{"name","driver":"bridge","subnet":"","internal":false,"nodes":[0,2],"cluster":false}` — два узла и больше означают кластерную сеть |
| DELETE | `/api/networks/{name}` | удалить; `?node_id=` — только с этого узла, без параметра — со всех |

### Сети кластера

Сеть, задействованная больше чем на одном узле, становится кластерной сама: на каждом
узле она заводится своей подсетью из пула узла (`docker_subnet`), маршруты между
подсетями даёт меш WireGuard, а общие имена (`<стек>-<сервис>`) раздаёт резолвер
Dockster — его адрес попадает сервисам в `dns:`.

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/networks/cluster` | `[{"name","cluster","declared","warning","nodes":[{"node_id","node_name","present","subnet","planned","resolver","containers","in_use"}]}]` |
| GET | `/api/networks/dns` | `{"records":[{"name","ip"}],"nodes":[{"node_id","node_name","state":{"running","addr","records","upstream"}}]}` |
| POST | `/api/networks/apply` | завести кластерные сети на узлах и обновить таблицу имён → `{"log":[],"networks":3,"records":12}` |
| PUT | `/api/networks/{name}/cluster` | `{"cluster":true,"nodes":[0,2]}` — включить или выключить кластерный режим вручную |

---

## Images

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/images` | `[{"id","tags":[],"size":123,"created":"RFC3339","used":true}]` |
| POST | `/api/images/prune` | `{"dangling":true}` → `{"reclaimed": 12345}` |

---

## System

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/system/info` | `{"docker_version","compose_version","containers":{"running":1,"total":2},"images":3,"cpu":4,"mem_total":123,"os":"","dockster_version":"1.0.0","data_dir":"/data"}` |
| GET | `/api/system/stats` | **SSE** сводные метрики хоста раз в 2 с: `{"cpu_percent":12.3,"mem_used":1,"mem_total":2,"containers_running":5}` |
| GET | `/api/system/version` | `?refresh=1` обходит получасовой кэш → `{"current","latest","outdated","source":"github\|ghcr","error","checked_at"}`. Реестр закрыт — `latest` пустой, и это не ошибка |
| GET | `/api/system/events` | **SSE** события docker: `{"type":"container","action":"start","id":"","name":""}` |
| GET | `/api/settings` | `{"shared_network":"dockster_shared","auto_update_cron":"","log_tail":200,"rolling_timeout":120,"listen":"","panel_hostname":"","panel_target":"","node_image":"ghcr.io/asyncdargen/dockster:latest","agent_port":8081}` |
| PUT | `/api/settings` | обновление |

`node_image` и `agent_port` подставляются в скрипт установки узла и в установку по SSH.

---

## Фаервол

```jsonc
FirewallRule  { "id":1, "node_id":0, "action":"allow|deny", "proto":"tcp|udp|any",
                "port":"443", "source":"", "comment":"", "disabled":false }

FirewallPreset { "id":1, "name":"Веб-сервер", "description":"",
                 "default_incoming":"|allow|deny",   // перекрывает политику узла
                 "builtin": true, "rules":[FirewallRule] }

NodeFirewall  { "node_id":2, "enabled":true, "default_incoming":"", "backend":"iptables|ufw",
                "presets":[1,3],                      // несколько пресетов на узел
                "rules":[FirewallRule] }              // правила только этого узла

FirewallConfig { "enabled":false, "default_incoming":"allow", "auto_bypass":true,
                 "ssh_port":22, "rules":[FirewallRule], "presets":[FirewallPreset],
                 "nodes":[NodeFirewall] }
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/firewall` | `{"config":FirewallConfig,"nodes":[{"node_id","name","state","error"}]}` |
| PUT | `/api/firewall` | сохранить конфигурацию целиком (новым правилам и пресетам ставьте `id: 0`) |
| POST | `/api/firewall/apply` | применить на всех узлах → `{"log":[],"nodes":[],"error":""}` |
| GET | `/api/firewall/preview?node_id=` | что именно выполнится на узле |
| POST | `/api/firewall/install-ufw` | `{"node_id":2}` — поставить ufw пакетным менеджером узла |

Итоговый набор правил узла: общие правила кластера (с `node_id` 0 или своим), затем
правила подключённых пресетов в порядке подключения, затем собственные правила узла.
Политика берётся из узла; если у него пусто — из пресетов (deny строже allow), иначе общая.
Узла без записи в `nodes` фаервол не касается вовсе.

---

## Cloudflare Tunnel

```jsonc
CFStatus {
  "configured": bool,
  "mode": "api|token|off",
  "account_id": "", "account_name": "",
  "tunnel": {"id":"uuid","name":"dockster","status":"healthy|down|unknown","connections":4},
  "cloudflared": {"running":bool,"container_id":"","image":"cloudflare/cloudflared:latest","version":""},
  "routes_count": 3,
  // Туннель у каждого узла свой: домен публикует машина, где работает стек
  "nodes": [{
    "node_id":1,"node_name":"Локальный узел","local":true,
    "tunnel_id":"uuid","tunnel_name":"dockster-local",
    "status":"healthy","connections":4,"routes":2,"cloudflared_running":true
  }]
}

CFRoute {
  "id": 1, "hostname":"app.example.com", "zone_id":"...", "zone_name":"example.com",
  "stack_id": 10, "stack_name":"Web app", "service":"web", "port": 8080,
  "scheme":"http", "path":"", "target":"http://web-app-web:8080",
  "dns_ok": bool, "created_at":"RFC3339"
}
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/cloudflare/status` | статус |
| PUT | `/api/cloudflare/config` | `{"mode":"api","api_token":"...","account_id":"..."}` или `{"mode":"token","tunnel_token":"..."}` |
| POST | `/api/cloudflare/verify` | проверить токен → `{"ok":true,"accounts":[{"id","name"}]}` |
| GET | `/api/cloudflare/zones` | `[{"id","name","status"}]` |
| GET | `/api/cloudflare/tunnels` | `[{"id","name","status","created_at","connections"}]` |
| POST | `/api/cloudflare/tunnels` | `{"name":"...","node_id":1}` → создать туннель и закрепить за узлом |
| POST | `/api/cloudflare/tunnels/{id}/select` | `{"node_id":1}` — закрепить существующий туннель за узлом |
| POST | `/api/cloudflare/nodes/{id}/detach` | снять туннель с узла (в Cloudflare туннель остаётся) |
| DELETE | `/api/cloudflare/tunnels/{id}` | удалить туннель |
| GET | `/api/cloudflare/routes` | список маршрутов |
| POST | `/api/cloudflare/routes` | `{"hostname","zone_id","stack_id","service","port","scheme","path","create_dns":true}` |
| PUT | `/api/cloudflare/routes/{id}` | обновить |
| DELETE | `/api/cloudflare/routes/{id}` | удалить (`?delete_dns=1`) |
| POST | `/api/cloudflare/apply` | сгенерировать ingress, синхронизировать DNS, перезапустить cloudflared → `{"ok":true,"log":"..."}` |
| POST | `/api/cloudflare/restart` | перезапуск контейнера cloudflared |
| GET | `/api/cloudflare/logs` | **SSE** логи cloudflared |
| GET | `/api/cloudflare/config-preview?node_id=` | конфигурация конкретного узла |

---

## Соглашения SSE

Все SSE-эндпоинты отдают `Content-Type: text/event-stream`. Клиент использует нативный `EventSource`
(cookie передаётся автоматически). Типы событий: `log`, `data`, `done`, `error`, `ping` (keepalive раз в 20 с).

---

## Узлы кластера

```jsonc
ClusterNode {
  "id": 2, "name": "Панели", "slug": "paneli", "local": false,
  "role": "master|agent",
  "endpoint": "http://10.0.0.5:8081", "description": "",
  "wg_enabled": true, "wg_address": "10.90.0.2", "wg_public_key": "...",
  "wg_endpoint": "1.2.3.4:51820", "wg_port": 51820,
  "docker_subnet": "172.29.0.0/16",
  "cf_tunnel_id": "", "cf_tunnel_name": "",
  "ssh_host": "1.2.3.4", "ssh_port": 22, "ssh_user": "root",
  "ssh_auth": "|password|key|managed", "has_ssh": true,
  "manage_ssh": false,                  // Dockster держит вход на машину под контролем
  "status": "online|offline|error", "version": "1.1.0", "docker_version": "28.1.1",
  "latest_version": "1.2.0", "outdated": true,  // пусто, если версию узнать не удалось
  "last_error": "", "last_seen": "RFC3339|null",
  "stacks": 3, "containers": 7
}
```

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/nodes` | список узлов |
| POST | `/api/nodes` | `{"name","endpoint","token","wg_enabled","wg_endpoint","wg_port","wg_address","docker_subnet","ssh_*"}` |
| PUT | `/api/nodes/{id}` | обновить (пустой `token` — не менять) |
| DELETE | `/api/nodes/{id}` | удалить (нельзя, если на узле остались стеки) |
| POST | `/api/nodes/{id}/probe` | проверить связь |
| POST | `/api/nodes/{id}/update` | `{"image":""}` — скачать свежий образ и пересоздать контейнер узла → `{"started","image","container","message","log":[]}` |
| POST | `/api/nodes/{id}/ssh-access` | применить политику SSH-доступа прямо сейчас → `{"node_id","node","managed","log":[],"error"}` |
| POST | `/api/nodes/mesh/apply` | раздать конфигурацию WireGuard всем узлам → `{"ok":true,"log":"..."}` |

У стека появилось поле `node_id` (0 — узел мастера); оно принимается в `POST /api/stacks`
и `PUT /api/stacks/{id}`. Смена узла в учётной записи не переносит контейнеры: на прежнем
узле стек нужно погасить вручную — либо воспользоваться переносом (ниже).

### Установка узлов

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/nodes/bootstrap` | `?token=&port=&image=` → `{"script","command","token","image","port","data_dir","container"}` — скрипт полной установки узла |
| POST | `/api/nodes/provision` | установить агента на машину по SSH и добавить узел |
| GET | `/api/nodes/ssh-key` | публичный ключ панели → `{"public_key","fingerprint","comment","created_at","exists"}` |
| POST | `/api/nodes/ssh-key` | создать новый ключ (старый теряется) |

### Управление SSH-доступом

Ключи из этого списка Dockster раскладывает по машинам узлов с `manage_ssh: true` и выключает
там вход по паролю. Свои строки в `authorized_keys` он помечает комментарием `# dockster:<id>`
и трогает только их; пароль выключается лишь после того, как машина подтвердила наличие ключей.
Любое изменение списка применяется ко всем управляемым узлам в фоне.

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/ssh-keys` | `[{"id","name","key","fingerprint","created_at"}]` |
| POST | `/api/ssh-keys` | `{"name","key"}` — пустое название берётся из комментария ключа |
| PUT | `/api/ssh-keys/{id}` | `{"name","key"}` — пустой `key` меняет только название |
| DELETE | `/api/ssh-keys/{id}` | удалить |

Тело `POST /api/nodes/provision`:

```jsonc
{
  "name": "worker-2", "description": "",
  "host": "1.2.3.4", "ssh_port": 22, "user": "root",
  "auth": "password|key|managed",       // managed — ключ самой панели
  "password": "", "private_key": "", "passphrase": "",
  "save_credentials": false,             // сохранить доступ у узла
  "agent_port": 8081, "endpoint": "", "token": "", "image": "",
  "wg_enabled": false, "wg_endpoint": "", "wg_port": 51820
}
```

Ответ — `{"node": ClusterNode, "log": ["…"], "host_key": "SHA256:…", "endpoint": "http://…"}`.
Запрос синхронный и долгий (установка докера на чистой машине занимает минуты).

### Перенос роли мастера

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/cluster/handover` | состояние переноса |
| POST | `/api/cluster/handover` | `{"target_node_id","master_endpoint","agent_token","stop_stacks"}` → 202 |
| GET | `/api/cluster/handover/stream` | SSE-лог переноса (`log`, `done`) |

`master_endpoint` — адрес, по которому новый мастер будет обращаться к текущей машине,
когда та станет агентом. `agent_token` необязателен: без него секрет сгенерируется.

Порядок: снимок базы → передача состояния целевому узлу → его перезапуск в роли мастера →
ожидание ответа новой панели → понижение текущего мастера до агента. Пока новая панель не
ответила, старая остаётся рабочей, и перенос откатывается сам.

### Агентский API

Узел, запущенный с `DOCKSTER_ROLE=agent`, отдаёт `/agent/v1/*` и принимает только
`Authorization: Bearer <DOCKSTER_AGENT_TOKEN>`. Веб-интерфейса и базы у него нет.
Обращения всегда идут от мастера к агенту; обратных подключений нет.

Кроме операций над стеками и контейнерами агент отдаёт:

| Метод | Путь | Описание |
|---|---|---|
| POST | `/agent/v1/master/state` | принять состояние мастера (tar.gz с базой и каталогами) |
| POST | `/agent/v1/self/role` | `{"role":"master|agent","agent_token","restart":true}` |
| GET | `/agent/v1/self/role` | как узел видит себя: роль, контейнер, умеет ли перезапуститься |

Роль хранится в `<DOCKSTER_DATA>/role.json` и важнее переменных окружения: так узел
переключается перезапуском контейнера, не теряя проброшенные порты, тома и сети.

---

## API-токены

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/tokens` | список (значения не хранятся) |
| POST | `/api/tokens` | `{"name","scopes":["read","write"],"expires_days":0}` → `{"token":"dk_…","item":{…}}` |
| DELETE | `/api/tokens/{id}` | удалить |

Токен передаётся заголовком `Authorization: Bearer dk_…`. Он принимается всеми
эндпоинтами `/api/nodes/*`; для изменяющих запросов нужен scope `write`.

---

## MCP

`POST /mcp` — Model Context Protocol поверх HTTP (протокол `2025-06-18`, JSON-RPC 2.0).
Авторизация — только API-токеном с правом записи. Подключение:

```
claude mcp add --transport http dockster https://<домен>/mcp \
  --header "Authorization: Bearer <токен>"
```

---

## Резервные копии

Копия — один `tar.gz` на прогон: `manifest.json`, `config/dockster.db`
(снимок базы), `config/projects.tar.gz` (каталоги стеков) и
`volumes/<узел>/<том>.tar.gz` (тома стеков со всех узлов кластера).

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/backups/destinations` | назначения; секреты не отдаются, вместо них `has_password`, `has_private_key`, `has_secret_key` |
| POST | `/api/backups/destinations` | создать |
| PUT | `/api/backups/destinations/{id}` | изменить; пустой секрет означает «оставить прежний» |
| DELETE | `/api/backups/destinations/{id}` | удалить (копии в хранилище остаются) |
| POST | `/api/backups/destinations/{id}/check` | проверка доступа → `{"ok":true}` либо `{"ok":false,"error":"…"}` |
| POST | `/api/backups/destinations/{id}/run` | снять копию сейчас → `{"run_id":N}` |
| GET | `/api/backups/artifacts?dest_id=` | копии в хранилищах; недоступное назначение отдаёт `error` вместо списка |
| DELETE | `/api/backups/artifacts?dest_id=&name=` | удалить копию |
| POST | `/api/backups/restore` | `{"dest_id","artifact","config","volumes","keep_stacks"}` → `{"run_id":N}` |
| GET | `/api/backups/runs?dest_id=&limit=` | история прогонов (без лога) |
| GET | `/api/backups/runs/{id}` | прогон вместе с логом |
| GET | `/api/backups/runs/{id}/stream` | SSE-лог прогона: `log`, `done` |

Назначение:

```json
{
  "name": "Домашний сервер",
  "type": "sftp",
  "enabled": true,
  "include_config": true,
  "include_volumes": true,
  "schedule": "1d",
  "keep_days": 30,
  "keep_count": 10,
  "host": "backup.example.com", "port": 22, "user": "backup",
  "password": "", "private_key": "", "dir": "/srv/dockster-backups"
}
```

`type` — `sftp` (host, port, user, password либо private_key, dir), `s3`
(endpoint, bucket, region, access_key, secret_key, prefix, path_style) или
`local` (dir на машине мастера). `schedule` — интервал (`30m`, `6h`, `1d`) либо
cron из пяти полей (`0 3 * * *`); пусто — только вручную.

Восстановление перед началом снимает защитную копию текущей конфигурации в
`<DATA>/backups/pre-restore-*.tar.gz`, гасит стеки, чьи тома есть в копии
(если не задан `keep_stacks`), раскладывает тома по узлам, возвращает каталоги
стеков и подменяет базу, после чего перезапускает контейнер панели.
