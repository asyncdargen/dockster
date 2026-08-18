// Проверка модели compose в Dockster: порты/тома с подстановками, сети с алиасами,
// секции networks/volumes верхнего уровня, round-trip без потерь.
import {
  parseCompose,
  stringifyCompose,
  containerPortOf,
  undeclaredResources,
} from '../.cache/composeModel.mjs'

let failed = 0
const check = (label, got, want) => {
  const g = JSON.stringify(got)
  const w = JSON.stringify(want)
  if (g !== w) {
    failed++
    console.log(`FAIL  ${label}\n        получено:  ${g}\n        ожидалось: ${w}`)
  } else {
    console.log(`ok    ${label}`)
  }
}

// ── 1. порты и тома с подстановками ────────────────────────────────────────
const yamlPorts = `services:
  app:
    image: nginx
    ports:
      - "127.0.0.1:3000:\${APP_PORT:-3000}"
      - "\${HOST_PORT:-8080}:\${APP_PORT:-3000}"
      - "8080:80"
      - "[::1]:8080:80"
      - "8080:80/udp"
      - "\${APP_PORT:-3000}/udp"
      - "3000-3005:3000-3005"
    volumes:
      - "\${DATA_DIR:-./data}:/app/data:ro"
      - "./src:/app/src"
`
{
  const { doc, error } = parseCompose(yamlPorts)
  check('порты: парсинг без ошибок', error, '')
  const p = doc.services[0].ports
  check('порт с подстановкой: host', p[0].host, '127.0.0.1:3000')
  check('порт с подстановкой: container', p[0].container, '${APP_PORT:-3000}')
  check('обе части подстановки', [p[1].host, p[1].container], ['${HOST_PORT:-8080}', '${APP_PORT:-3000}'])
  check('обычный порт', [p[2].host, p[2].container], ['8080', '80'])
  check('IPv6-хост', [p[3].host, p[3].container], ['[::1]:8080', '80'])
  check('протокол', [p[4].host, p[4].container, p[4].proto], ['8080', '80', 'udp'])
  check('подстановка + протокол', [p[5].host, p[5].container, p[5].proto], ['', '${APP_PORT:-3000}', 'udp'])
  check('диапазон', [p[6].host, p[6].container], ['3000-3005', '3000-3005'])
  const v = doc.services[0].volumes
  check('том с подстановкой', [v[0].src, v[0].dst, v[0].mode], ['${DATA_DIR:-./data}', '/app/data', 'ro'])
  check('обычный том', [v[1].src, v[1].dst], ['./src', '/app/src'])
  const out = stringifyCompose(doc)
  for (const spec of [
    '127.0.0.1:3000:${APP_PORT:-3000}',
    '${HOST_PORT:-8080}:${APP_PORT:-3000}',
    '[::1]:8080:80',
    '${APP_PORT:-3000}/udp',
    '${DATA_DIR:-./data}:/app/data:ro',
  ]) {
    check(`round-trip: ${spec}`, out.includes(spec), true)
  }
}

// ── 2. containerPortOf ─────────────────────────────────────────────────────
for (const [spec, want] of [
  ['8080:80/tcp', 80],
  ['80', 80],
  ['127.0.0.1:3000:${APP_PORT:-3000}', 3000],
  ['${APP_PORT-3000}', 3000],
  ['3000-3005:3000-3005', 3000],
  ['[::1]:8080:80', 80],
  ['8080:${APP_PORT}', null],
]) {
  check(`containerPortOf(${spec})`, containerPortOf(spec), want)
}

// ── 3. сети сервиса и алиасы ───────────────────────────────────────────────
const yamlNets = `services:
  api:
    image: nginx
    networks:
      - backend
      - frontend
  worker:
    image: busybox
    networks:
      default: null
      shared:
        aliases:
          - worker-alias
          - second
      mesh:
        ipv4_address: 10.0.0.5
networks:
  backend:
    driver: bridge
  frontend: null
  shared:
    external: true
    name: dockster_shared
  mesh:
    driver: bridge
    internal: true
volumes:
  pgdata:
    driver: local
  external-vol:
    external: true
    name: real-volume-name
`
{
  const { doc, error } = parseCompose(yamlNets)
  check('сети: парсинг без ошибок', error, '')

  const api = doc.services.find((s) => s.name === 'api')
  check('список сетей → подключения', api.networks.map((n) => n.name), ['backend', 'frontend'])
  check('список сетей: алиасов нет', api.networks[0].aliases, [])

  const worker = doc.services.find((s) => s.name === 'worker')
  check('map-сети: имена', worker.networks.map((n) => n.name), ['default', 'shared', 'mesh'])
  check('алиасы читаются', worker.networks[1].aliases, ['worker-alias', 'second'])
  check('прочие поля сети сохранены', worker.networks[2].extra, { ipv4_address: '10.0.0.5' })

  check('networks верхнего уровня: ключи', doc.networks.map((n) => n.key), [
    'backend',
    'frontend',
    'shared',
    'mesh',
  ])
  check('external-сеть', [doc.networks[2].external, doc.networks[2].name], [true, 'dockster_shared'])
  check('driver сети', doc.networks[0].driver, 'bridge')
  check('internal ушёл в extra', doc.networks[3].extra, { internal: true })

  check('volumes верхнего уровня: ключи', doc.volumes.map((v) => v.key), ['pgdata', 'external-vol'])
  check('external-том', [doc.volumes[1].external, doc.volumes[1].name], [true, 'real-volume-name'])

  const out = stringifyCompose(doc)
  const back = parseCompose(out).doc
  check('round-trip: алиасы', back.services.find((s) => s.name === 'worker').networks[1].aliases, [
    'worker-alias',
    'second',
  ])
  check('round-trip: ipv4_address', back.services.find((s) => s.name === 'worker').networks[2].extra, {
    ipv4_address: '10.0.0.5',
  })
  check('round-trip: список сетей остался списком', out.includes('- backend'), true)
  check('round-trip: external том', back.volumes[1].external, true)
  check('round-trip: имя внешнего тома', back.volumes[1].name, 'real-volume-name')
  check('round-trip: internal сети', back.networks[3].extra, { internal: true })
}

// ── 4. поиск необъявленных ресурсов (баг, сломавший remnawave-test) ────────
const yamlBroken = `services:
  app:
    image: nginx
    volumes:
      - valkey-socket-test:/var/run/valkey
      - ./local:/app
    networks:
      - net-test
volumes:
  valkey-socket:
    name: valkey-socket
networks:
  other: null
`
{
  const { doc } = parseCompose(yamlBroken)
  const miss = undeclaredResources(doc)
  check('необъявленный том найден', miss.volumes, ['valkey-socket-test'])
  check('необъявленная сеть найдена', miss.networks, ['net-test'])

  const ok = parseCompose(`services:
  app:
    image: nginx
    volumes:
      - data:/var/lib
    networks:
      - net
volumes:
  data: null
networks:
  net: null
`).doc
  check('корректный стек — претензий нет', undeclaredResources(ok), { volumes: [], networks: [] })
}

// ── 4b. лимиты ресурсов ────────────────────────────────────────────────────
{
  const y = `services:
  a:
    image: nginx
    deploy:
      replicas: 2
      resources:
        limits:
          cpus: '0.50'
          memory: 512M
          pids: 100
        reservations:
          cpus: '0.25'
          memory: 256M
  b:
    image: redis
    mem_limit: 256m
    cpus: 0.5
    pids_limit: 50
`
  const { doc } = parseCompose(y)
  const a = doc.services[0].resources
  check('лимиты из deploy: cpus', a.cpus, '0.50')
  check('лимиты из deploy: memory', a.memory, '512M')
  check('лимиты из deploy: pids', a.pids, '100')
  check('резервы: cpus', a.cpusReserve, '0.25')
  check('резервы: memory', a.memoryReserve, '256M')

  const b = doc.services[1].resources
  check('короткая форма mem_limit', b.memory, '256m')
  check('короткая форма cpus', b.cpus, '0.5')
  check('короткая форма pids_limit', b.pids, '50')

  const out = stringifyCompose(doc)
  const back = parseCompose(out).doc
  check('round-trip: лимиты сохранены', back.services[0].resources.memory, '512M')
  check('round-trip: replicas не потерялись', out.includes('replicas: 2'), true)
  check('короткие формы нормализованы в deploy', back.services[1].resources.memory, '256m')
  check('короткая форма mem_limit убрана', out.includes('mem_limit'), false)

  // Снятие лимитов не должно оставлять пустой deploy.resources, но deploy сохраняется
  back.services[0].resources = { cpus: '', memory: '', pids: '', cpusReserve: '', memoryReserve: '' }
  const cleared = parseCompose(stringifyCompose(back)).doc
  const a2 = cleared.services[0]
  check('лимиты сняты', [a2.resources.cpus, a2.resources.memory, a2.resources.pids], ['', '', ''])
  check('пустой resources не остался', JSON.stringify(a2.extra.deploy), '{"replicas":2}')
}

// ── 4c. комментарии переживают правку в конструкторе ───────────────────────
{
  const y = `# Стек фронта
services:
  # веб-морда
  web:
    image: nginx:alpine # держим alpine
    ports:
      - "8080:80"
      # - "443:443"
    environment:
      # логи пишем в stdout
      LOG_TARGET: stdout
volumes:
  # тут лежат сертификаты
  certs: null
`
  const { doc } = parseCompose(y)
  doc.services[0].image = 'nginx:1.27'
  const out = stringifyCompose(doc)

  check('шапка файла сохранена', out.includes('# Стек фронта'), true)
  check('комментарий сервиса сохранён', out.includes('# веб-морда'), true)
  check('комментарий строки сохранён', out.includes('# держим alpine'), true)
  check('закомментированный порт сохранён', out.includes('# - "443:443"'), true)
  check('комментарий переменной сохранён', out.includes('# логи пишем в stdout'), true)
  check('комментарий тома сохранён', out.includes('# тут лежат сертификаты'), true)
  check('правка применилась', out.includes('nginx:1.27'), true)

  // Изменение списка не должно стирать комментарии у соседних элементов
  const { doc: d2 } = parseCompose(y)
  d2.services[0].ports.push({ host: '9090', container: '90' })
  const out2 = stringifyCompose(d2)
  check('после правки портов комментарий на месте', out2.includes('# - "443:443"'), true)
  check('новый порт добавлен', out2.includes('"9090:90"'), true)

  // Удаление сервиса уносит и его комментарий, остальной файл цел
  const { doc: d3 } = parseCompose(y)
  d3.services.splice(0, 1)
  const out3 = stringifyCompose(d3)
  check('комментарий удалённого сервиса убран', out3.includes('# веб-морда'), false)
  check('чужие комментарии целы', out3.includes('# тут лежат сертификаты'), true)
}

// ── 5. пустой документ ─────────────────────────────────────────────────────
{
  const { doc } = parseCompose('')
  check('пустой YAML', [doc.services.length, doc.networks.length, doc.volumes.length], [0, 0, 0])
  check('пустой → пустая строка', stringifyCompose(doc), '')
}

console.log(failed === 0 ? '\nВСЁ ЗЕЛЁНОЕ' : `\nПРОВАЛОВ: ${failed}`)
process.exit(failed === 0 ? 0 : 1)
