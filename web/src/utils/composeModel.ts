// Клиентская модель docker-compose: парсинг YAML → редактируемая структура и обратно.
// Всё, что GUI не умеет редактировать, складывается в `extra` и восстанавливается без потерь.

import { parse, Scalar } from 'yaml'
import { SERVICE_TEMPLATES } from '@/utils/composeTemplates'
import { mergeYaml } from '@/utils/yamlMerge'

export interface PortEntry {
  host: string
  container: string
  proto?: string
}

export interface VolumeEntry {
  src: string
  dst: string
  mode?: string
}

export interface HealthcheckModel {
  test: string
  interval: string
  retries: string
  timeout: string
}

/**
 * Лимиты ресурсов сервиса. В compose живут в `deploy.resources`; короткие формы
 * (`mem_limit`, `cpus`, `pids_limit`) читаются, но при сохранении нормализуются в `deploy`.
 */
export interface ResourceLimits {
  cpus: string
  memory: string
  pids: string
  cpusReserve: string
  memoryReserve: string
}

/** Подключение сервиса к сети: имя сети + сетевые алиасы внутри неё. */
export interface NetworkAttachment {
  name: string
  aliases: string[]
  /** Прочее из map-формы (ipv4_address, priority…) — сохраняется без потерь. */
  extra: Record<string, unknown>
}

/**
 * Объявление сети или тома в секции верхнего уровня.
 * `key` — то, по чему на ресурс ссылаются сервисы; `name` — фактическое имя в Docker.
 */
export interface ResourceDef {
  key: string
  name: string
  external: boolean
  driver: string
  /** Прочие поля (internal, attachable, ipam, labels…) — сохраняются как есть. */
  extra: Record<string, unknown>
}

export interface ServiceModel {
  name: string
  image: string
  container_name: string
  command: string
  restart: string
  ports: PortEntry[]
  volumes: VolumeEntry[]
  environment: { key: string; value: string; secret: boolean }[]
  depends_on: string[]
  networks: NetworkAttachment[]
  healthcheck: HealthcheckModel | null
  resources: ResourceLimits
  labels: { key: string; value: string; secret: boolean }[]
  /** Поля, которые GUI не редактирует — сохраняются как есть при обратной записи. */
  extra: Record<string, unknown>
}

export interface ComposeDoc {
  services: ServiceModel[]
  /** Секция `networks:` верхнего уровня. */
  networks: ResourceDef[]
  /** Секция `volumes:` верхнего уровня. */
  volumes: ResourceDef[]
  /** Всё остальное: version, x-*, configs, secrets … */
  topLevel: Record<string, unknown>
  /**
   * Исходный текст файла. Обратная запись вливает модель в него, а не печатает
   * документ заново, — так комментарии и порядок ключей переживают правки в GUI.
   */
  source: string
}

/** Ключи сервиса, которыми владеет GUI: в `extra` они не попадают. */
const KNOWN_KEYS = new Set([
  'image',
  'container_name',
  'command',
  'restart',
  'ports',
  'volumes',
  'environment',
  'depends_on',
  'networks',
  'healthcheck',
  'labels',
  'deploy',
  'mem_limit',
  'mem_reservation',
  'cpus',
  'pids_limit',
])

// --- утилиты приведения типов ---

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/** Скаляр → строка; null/undefined/объект → пустая строка. */
function scalarToString(v: unknown): string {
  if (v === null || v === undefined) return ''
  if (typeof v === 'string') return v
  if (typeof v === 'number' || typeof v === 'boolean') return String(v)
  return ''
}

function toStringList(v: unknown): string[] {
  if (Array.isArray(v)) return v.map(scalarToString).filter((s) => s !== '')
  const s = scalarToString(v)
  return s ? [s] : []
}

/** Пара key/value из строки вида `KEY=value` (значение может содержать `=`). */
function splitPair(line: string): { key: string; value: string } {
  const i = line.indexOf('=')
  if (i < 0) return { key: line.trim(), value: '' }
  return { key: line.slice(0, i).trim(), value: line.slice(i + 1) }
}

/** environment/labels: поддерживаются и map-форма, и список `- KEY=value`. */
function parsePairs(v: unknown): { key: string; value: string; secret: boolean }[] {
  const out: { key: string; value: string; secret: boolean }[] = []
  if (Array.isArray(v)) {
    for (const item of v) {
      const raw = scalarToString(item)
      if (!raw) continue
      const p = splitPair(raw)
      if (p.key) out.push({ key: p.key, value: p.value, secret: false })
    }
  } else if (isRecord(v)) {
    for (const [key, val] of Object.entries(v)) {
      out.push({ key, value: scalarToString(val), secret: false })
    }
  }
  return out
}

function pairsToMap(pairs: { key: string; value: string }[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const p of pairs) {
    const k = p.key.trim()
    if (k) out[k] = p.value
  }
  return out
}

/**
 * depends_on / networks сервиса допускают list- и map-форму.
 * Решение: в модель кладём только имена, а исходную map (с condition/aliases)
 * сохраняем в `extra` под тем же ключом — GUI её не показывает, а сериализация
 * восстанавливает map для сохранившихся имён и добавляет дефолт для новых.
 */
function parseNames(v: unknown): { names: string[]; map: Record<string, unknown> | null } {
  if (isRecord(v)) return { names: Object.keys(v), map: v }
  return { names: toStringList(v), map: null }
}

function namesToNode(
  names: string[],
  original: unknown,
  fallback: unknown,
): string[] | Record<string, unknown> {
  if (!isRecord(original)) return names
  const out: Record<string, unknown> = {}
  for (const n of names) out[n] = n in original ? original[n] : fallback
  return out
}

// --- сети сервиса ---

/**
 * Сети сервиса бывают списком имён (`- backend`) и map с деталями
 * (`backend: {aliases: […]}`) — в модели всегда список подключений.
 */
function parseAttachments(v: unknown): NetworkAttachment[] {
  if (isRecord(v)) {
    return Object.entries(v).map(([name, body]) => {
      const att: NetworkAttachment = { name, aliases: [], extra: {} }
      if (isRecord(body)) {
        att.aliases = toStringList(body.aliases)
        for (const [k, val] of Object.entries(body)) {
          if (k !== 'aliases') att.extra[k] = val
        }
      }
      return att
    })
  }
  return toStringList(v).map((name) => ({ name, aliases: [], extra: {} }))
}

/** Пока ни у кого нет алиасов и доп. полей — пишем компактный список имён. */
function attachmentsToNode(list: NetworkAttachment[]): string[] | Record<string, unknown> {
  const detailed = list.some((a) => a.aliases.some(Boolean) || Object.keys(a.extra).length)
  if (!detailed) return list.map((a) => a.name)
  const out: Record<string, unknown> = {}
  for (const a of list) {
    const body: Record<string, unknown> = { ...a.extra }
    const aliases = a.aliases.filter(Boolean)
    if (aliases.length) body.aliases = aliases
    out[a.name] = Object.keys(body).length ? body : null
  }
  return out
}

// --- сети и тома верхнего уровня ---

/** Поля, которыми владеет GUI: остальные из объявления ресурса уходят в `extra`. */
const RESOURCE_KEYS = new Set(['name', 'external', 'driver'])

function parseResources(v: unknown): ResourceDef[] {
  if (isRecord(v)) {
    return Object.entries(v).map(([key, body]) => {
      const def: ResourceDef = { key, name: '', external: false, driver: '', extra: {} }
      if (!isRecord(body)) return def
      def.name = scalarToString(body.name)
      def.driver = scalarToString(body.driver)
      // `external` бывает булевым и устаревшей map-формой `external: {name: …}`
      if (body.external === true || scalarToString(body.external) === 'true') def.external = true
      else if (isRecord(body.external)) {
        def.external = true
        if (!def.name) def.name = scalarToString(body.external.name)
      }
      for (const [k, val] of Object.entries(body)) {
        if (!RESOURCE_KEYS.has(k)) def.extra[k] = val
      }
      return def
    })
  }
  return toStringList(v).map((key) => ({
    key,
    name: '',
    external: false,
    driver: '',
    extra: {},
  }))
}

function resourcesToNode(list: ResourceDef[]): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const r of list) {
    const key = r.key.trim()
    if (!key) continue
    const body: Record<string, unknown> = {}
    if (r.name.trim()) body.name = r.name.trim()
    if (r.external) body.external = true
    if (r.driver.trim()) body.driver = r.driver.trim()
    for (const [k, v] of Object.entries(r.extra)) {
      if (v !== undefined) body[k] = v
    }
    out[key] = Object.keys(body).length ? body : null
  }
  return out
}

/** Имена ресурсов, на которые ссылаются сервисы, — для проверки объявлений. */
export function referencedVolumes(doc: ComposeDoc): string[] {
  const out = new Set<string>()
  for (const s of doc.services) {
    for (const v of s.volumes) {
      const src = v.src.trim()
      // Путь с хоста (./data, /srv/x, ${DIR}) томом не является
      if (!src || src.startsWith('.') || src.startsWith('/') || src.startsWith('$')) continue
      out.add(src)
    }
  }
  return [...out]
}

export function referencedNetworks(doc: ComposeDoc): string[] {
  const out = new Set<string>()
  for (const s of doc.services) {
    for (const n of s.networks) {
      const name = n.name.trim()
      if (name && name !== 'default') out.add(name)
    }
  }
  return [...out]
}

/**
 * Ресурсы, на которые ссылаются сервисы, но которых нет в секции верхнего уровня.
 * Ровно этот рассинхрон делает compose-проект невалидным.
 */
export function undeclaredResources(doc: ComposeDoc): { volumes: string[]; networks: string[] } {
  const declaredVolumes = new Set(doc.volumes.map((v) => v.key.trim()))
  const declaredNetworks = new Set(doc.networks.map((n) => n.key.trim()))
  return {
    volumes: referencedVolumes(doc).filter((v) => !declaredVolumes.has(v)),
    networks: referencedNetworks(doc).filter((n) => !declaredNetworks.has(n)),
  }
}

// --- разбор спецификаций с подстановками ---

/**
 * Позиции символа `ch`, не попавшие внутрь подстановки `${…}` или скобок IPv6-адреса `[…]`.
 * В `127.0.0.1:3000:${APP_PORT:-3000}` двоеточие из `:-` принадлежит подстановке
 * и частей спецификации не разделяет.
 */
function positionsOutsideSubst(s: string, ch: string): number[] {
  const out: number[] = []
  let depth = 0
  let bracket = 0
  for (let i = 0; i < s.length; i++) {
    const c = s[i]
    if (c === '$' && s[i + 1] === '{') {
      depth++
      i++
    } else if (c === '}' && depth > 0) depth--
    else if (depth === 0 && c === '[') bracket++
    else if (depth === 0 && c === ']' && bracket > 0) bracket--
    else if (depth === 0 && bracket === 0 && c === ch) out.push(i)
  }
  return out
}

function lastIndexOutsideSubst(s: string, ch: string): number {
  const pos = positionsOutsideSubst(s, ch)
  return pos.length ? pos[pos.length - 1] : -1
}

function splitOutsideSubst(s: string, ch: string): string[] {
  const out: string[] = []
  let start = 0
  for (const p of positionsOutsideSubst(s, ch)) {
    out.push(s.slice(start, p))
    start = p + 1
  }
  out.push(s.slice(start))
  return out
}

/** Значение по умолчанию из `${VAR:-3000}` и `${VAR-3000}`; без умолчания — пустая строка. */
function substDefault(s: string): string {
  if (!s.startsWith('${') || !s.endsWith('}')) return s
  const body = s.slice(2, -1)
  const colon = body.indexOf(':-')
  if (colon >= 0) return body.slice(colon + 2)
  const dash = body.indexOf('-')
  return dash > 0 ? body.slice(dash + 1) : ''
}

/**
 * Номер порта внутри контейнера из спецификации compose: `80`, `8080:80/tcp`,
 * `127.0.0.1:3000:${APP_PORT:-3000}`, `3000-3005:3000-3005`.
 * null — когда номер не выводится, например `${APP_PORT}` без значения по умолчанию.
 */
export function containerPortOf(spec: string): number | null {
  const body = splitOutsideSubst(spec.trim(), '/')[0]
  const parts = splitOutsideSubst(body, ':')
  let last = substDefault(parts[parts.length - 1])
  // Диапазон вида 3000-3005 — берём начало.
  const dash = last.indexOf('-')
  if (dash > 0) last = last.slice(0, dash)
  const n = Number(last)
  return Number.isFinite(n) && n > 0 ? n : null
}

// --- порты ---

function parsePort(v: unknown): PortEntry | null {
  if (typeof v === 'number') return { host: '', container: String(v) }
  if (isRecord(v)) {
    const container = scalarToString(v.target)
    const host = scalarToString(v.published)
    const proto = scalarToString(v.protocol)
    if (!container && !host) return null
    return { host, container: container || host, ...(proto ? { proto } : {}) }
  }
  const raw = scalarToString(v).trim()
  if (!raw) return null
  const slash = lastIndexOutsideSubst(raw, '/')
  const proto = slash > 0 ? raw.slice(slash + 1) : ''
  const body = slash > 0 ? raw.slice(0, slash) : raw
  const colon = lastIndexOutsideSubst(body, ':')
  // host может содержать IP (`127.0.0.1:8080:80`) — режем по последнему двоеточию
  const host = colon >= 0 ? body.slice(0, colon) : ''
  const container = colon >= 0 ? body.slice(colon + 1) : body
  if (!container) return null
  return { host, container, ...(proto ? { proto } : {}) }
}

/** Скаляр, который YAML обязан записать в двойных кавычках. */
function quoted(value: string): Scalar<string> {
  const node = new Scalar(value)
  node.type = Scalar.QUOTE_DOUBLE
  return node
}

function portToString(p: PortEntry): string {
  const host = p.host.trim()
  const container = p.container.trim()
  const base = host ? `${host}:${container}` : container
  return p.proto ? `${base}/${p.proto}` : base
}

// --- тома ---

function parseVolume(v: unknown): VolumeEntry | null {
  if (isRecord(v)) {
    const src = scalarToString(v.source)
    const dst = scalarToString(v.target)
    if (!dst) return null
    return { src, dst, ...(v.read_only === true ? { mode: 'ro' } : {}) }
  }
  const raw = scalarToString(v).trim()
  if (!raw) return null
  const parts = splitOutsideSubst(raw, ':')
  if (parts.length === 1) return { src: '', dst: parts[0] }
  if (parts.length === 2) return { src: parts[0], dst: parts[1] }
  // named-volume/путь + точка монтирования + режим
  return { src: parts[0], dst: parts[1], mode: parts.slice(2).join(':') }
}

function volumeToString(v: VolumeEntry): string {
  const src = v.src.trim()
  const dst = v.dst.trim()
  const base = src ? `${src}:${dst}` : dst
  return v.mode ? `${base}:${v.mode}` : base
}

// --- healthcheck ---

/** test бывает строкой и массивом (`["CMD-SHELL", "…"]`) — в модели всегда строка. */
function parseHealthcheck(v: unknown): HealthcheckModel | null {
  if (!isRecord(v)) return null
  let test = ''
  const raw = v.test
  if (Array.isArray(raw)) {
    const parts = raw.map(scalarToString)
    const head = parts[0] ?? ''
    test =
      head === 'CMD-SHELL' || head === 'CMD'
        ? parts.slice(1).join(' ')
        : head === 'NONE'
          ? 'NONE'
          : parts.join(' ')
  } else {
    test = scalarToString(raw)
  }
  return {
    test,
    interval: scalarToString(v.interval),
    retries: scalarToString(v.retries),
    timeout: scalarToString(v.timeout),
  }
}

function healthcheckToNode(h: HealthcheckModel): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  const test = h.test.trim()
  if (test) {
    // Строка может быть готовым JSON-массивом (`["CMD", "curl", "-f", "…"]`) — пишем как массив
    let arr: string[] | null = null
    if (test.startsWith('[')) {
      try {
        const parsed: unknown = JSON.parse(test)
        if (Array.isArray(parsed) && parsed.every((x) => typeof x === 'string')) arr = parsed
      } catch {
        arr = null
      }
    }
    out.test = arr ?? (test === 'NONE' ? ['NONE'] : ['CMD-SHELL', test])
  }
  if (h.interval.trim()) out.interval = h.interval.trim()
  if (h.timeout.trim()) out.timeout = h.timeout.trim()
  const retries = h.retries.trim()
  if (retries) out.retries = /^\d+$/.test(retries) ? Number(retries) : retries
  return out
}

// --- ресурсы ---

export function emptyResources(): ResourceLimits {
  return { cpus: '', memory: '', pids: '', cpusReserve: '', memoryReserve: '' }
}

export function hasResources(r: ResourceLimits): boolean {
  return Boolean(r.cpus || r.memory || r.pids || r.cpusReserve || r.memoryReserve)
}

/**
 * Читает лимиты из `deploy.resources`, а если их нет — из коротких форм уровня сервиса.
 * Короткие формы поддерживает только docker compose, поэтому при записи всё сводится к `deploy`.
 */
function parseResourceLimits(node: Record<string, unknown>): ResourceLimits {
  const out = emptyResources()
  const deploy = isRecord(node.deploy) ? node.deploy : null
  const res = deploy && isRecord(deploy.resources) ? deploy.resources : null
  if (res) {
    if (isRecord(res.limits)) {
      out.cpus = scalarToString(res.limits.cpus)
      out.memory = scalarToString(res.limits.memory)
      out.pids = scalarToString(res.limits.pids)
    }
    if (isRecord(res.reservations)) {
      out.cpusReserve = scalarToString(res.reservations.cpus)
      out.memoryReserve = scalarToString(res.reservations.memory)
    }
  }
  if (!out.cpus) out.cpus = scalarToString(node.cpus)
  if (!out.memory) out.memory = scalarToString(node.mem_limit)
  if (!out.pids) out.pids = scalarToString(node.pids_limit)
  if (!out.memoryReserve) out.memoryReserve = scalarToString(node.mem_reservation)
  return out
}

/** Собирает `deploy`, сохраняя всё, что GUI не редактирует (replicas, placement…). */
function deployWithResources(r: ResourceLimits, original: unknown): unknown {
  const base: Record<string, unknown> = isRecord(original) ? { ...original } : {}
  const limits: Record<string, unknown> = {}
  const reservations: Record<string, unknown> = {}

  if (r.cpus.trim()) limits.cpus = r.cpus.trim()
  if (r.memory.trim()) limits.memory = r.memory.trim()
  const pids = r.pids.trim()
  if (pids) limits.pids = /^\d+$/.test(pids) ? Number(pids) : pids
  if (r.cpusReserve.trim()) reservations.cpus = r.cpusReserve.trim()
  if (r.memoryReserve.trim()) reservations.memory = r.memoryReserve.trim()

  const resources: Record<string, unknown> = {}
  if (Object.keys(limits).length) resources.limits = limits
  if (Object.keys(reservations).length) resources.reservations = reservations

  if (Object.keys(resources).length) base.resources = resources
  else delete base.resources

  return Object.keys(base).length ? base : undefined
}

// --- сервис ---

function serviceFromNode(name: string, node: unknown): ServiceModel {
  const s = emptyService(name)
  if (!isRecord(node)) return s

  s.image = scalarToString(node.image)
  s.container_name = scalarToString(node.container_name)
  // command бывает массивом (`["sh", "-c", "…"]`) — склеиваем в строку
  s.command = Array.isArray(node.command)
    ? node.command.map(scalarToString).join(' ')
    : scalarToString(node.command)
  s.restart = scalarToString(node.restart)

  if (Array.isArray(node.ports)) {
    for (const p of node.ports) {
      const parsed = parsePort(p)
      if (parsed) s.ports.push(parsed)
    }
  }
  if (Array.isArray(node.volumes)) {
    for (const v of node.volumes) {
      const parsed = parseVolume(v)
      if (parsed) s.volumes.push(parsed)
    }
  }

  s.resources = parseResourceLimits(node)
  s.environment = parsePairs(node.environment)
  s.labels = parsePairs(node.labels)
  s.healthcheck = parseHealthcheck(node.healthcheck)

  const deps = parseNames(node.depends_on)
  s.depends_on = deps.names
  s.networks = parseAttachments(node.networks)

  for (const [k, v] of Object.entries(node)) {
    if (!KNOWN_KEYS.has(k)) s.extra[k] = v
  }
  // map-форму depends_on сохраняем отдельно, чтобы не потерять condition
  if (deps.map) s.extra.depends_on = deps.map
  // deploy держим целиком: GUI правит только resources, остальное (replicas, placement) не наше
  if (node.deploy !== undefined) s.extra.deploy = node.deploy

  return s
}

export function serviceToYamlNode(s: ServiceModel): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  if (s.image.trim()) out.image = s.image.trim()
  if (s.container_name.trim()) out.container_name = s.container_name.trim()
  if (s.command.trim()) out.command = s.command.trim()
  if (s.restart.trim()) out.restart = s.restart.trim()

  // Порты пишем в кавычках — принятый в compose стиль, исключает трактовку `22:22` как числа
  const ports = s.ports.filter((p) => p.container.trim()).map(portToString).map(quoted)
  if (ports.length) out.ports = ports

  const volumes = s.volumes.filter((v) => v.dst.trim()).map(volumeToString)
  if (volumes.length) out.volumes = volumes

  const env = pairsToMap(s.environment)
  if (Object.keys(env).length) out.environment = env

  const depends = s.depends_on.filter(Boolean)
  if (depends.length) {
    out.depends_on = namesToNode(depends, s.extra.depends_on, { condition: 'service_started' })
  }

  const nets = s.networks.filter((n) => n.name.trim())
  if (nets.length) out.networks = attachmentsToNode(nets)

  const deploy = deployWithResources(s.resources, s.extra.deploy)
  if (deploy !== undefined) out.deploy = deploy

  if (s.healthcheck) {
    const hc = healthcheckToNode(s.healthcheck)
    if (Object.keys(hc).length) out.healthcheck = hc
  }

  const labels = pairsToMap(s.labels)
  if (Object.keys(labels).length) out.labels = labels

  for (const [k, v] of Object.entries(s.extra)) {
    // depends_on/networks из extra уже учтены выше
    if (KNOWN_KEYS.has(k)) continue
    if (v === undefined) continue
    out[k] = v
  }

  return out
}

export function emptyService(name: string): ServiceModel {
  return {
    name,
    image: '',
    container_name: '',
    command: '',
    restart: '',
    ports: [],
    volumes: [],
    environment: [],
    depends_on: [],
    networks: [],
    healthcheck: null,
    resources: emptyResources(),
    labels: [],
    extra: {},
  }
}

/** Уникальное имя: `db`, `db-2`, `db-3` … */
function uniqueName(base: string, taken: string[]): string {
  if (!taken.includes(base)) return base
  for (let i = 2; ; i++) {
    const candidate = `${base}-${i}`
    if (!taken.includes(candidate)) return candidate
  }
}

export function serviceFromTemplate(key: string, existingNames: string[]): ServiceModel {
  const tpl = SERVICE_TEMPLATES[key] ?? SERVICE_TEMPLATES.empty
  const name = uniqueName(tpl.name, existingNames)
  return serviceFromNode(name, tpl.body)
}

// --- документ ---

export function parseCompose(yamlText: string): { doc: ComposeDoc | null; error: string } {
  let raw: unknown
  try {
    raw = parse(yamlText)
  } catch (e) {
    return { doc: null, error: e instanceof Error ? e.message : 'Не удалось разобрать YAML' }
  }
  if (raw === null || raw === undefined) {
    return { doc: { services: [], networks: [], volumes: [], topLevel: {}, source: yamlText }, error: '' }
  }
  if (!isRecord(raw)) return { doc: null, error: 'Корень compose-файла должен быть объектом' }

  const services: ServiceModel[] = []
  if (isRecord(raw.services)) {
    for (const [name, node] of Object.entries(raw.services)) {
      services.push(serviceFromNode(name, node))
    }
  } else if (raw.services !== undefined && raw.services !== null) {
    return { doc: null, error: 'Секция services должна быть объектом' }
  }

  const topLevel: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(raw)) {
    if (k !== 'services' && k !== 'networks' && k !== 'volumes') topLevel[k] = v
  }

  return {
    doc: {
      services,
      networks: parseResources(raw.networks),
      volumes: parseResources(raw.volumes),
      topLevel,
      source: yamlText,
    },
    error: '',
  }
}

export function stringifyCompose(doc: ComposeDoc): string {
  const out: Record<string, unknown> = {}
  if (doc.services.length) {
    const services: Record<string, unknown> = {}
    for (const s of doc.services) {
      const name = s.name.trim()
      if (!name) continue
      services[name] = serviceToYamlNode(s)
    }
    if (Object.keys(services).length) out.services = services
  }
  for (const [k, v] of Object.entries(doc.topLevel)) {
    if (v === undefined) continue
    out[k] = v
  }
  // networks/volumes идут последними — привычный для compose порядок секций
  const networks = resourcesToNode(doc.networks)
  if (Object.keys(networks).length) out.networks = networks
  const volumes = resourcesToNode(doc.volumes)
  if (Object.keys(volumes).length) out.volumes = volumes

  return mergeYaml(doc.source ?? '', out)
}
