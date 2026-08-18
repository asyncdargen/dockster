// Типы, повторяющие контракт docs/API.md

export interface EnvVar {
  key: string
  value: string
  secret: boolean
  /** Выключенная переменная хранится, но не передаётся compose. Отсутствие поля = включена. */
  enabled?: boolean
}

// --- Auth ---

export interface AuthState {
  setup_required: boolean
  authenticated: boolean
  username: string
}

export interface OkResponse {
  ok: boolean
  username?: string
}

// --- Spaces ---

export interface Space {
  id: number
  name: string
  slug: string
  description: string
  env: EnvVar[] | null
  networks: string[] | null
  attach_networks: boolean
  created_at: string
  updated_at: string
  stacks_count?: number
  running?: number
  total?: number
}

export interface SpacePayload {
  name: string
  description: string
  env: EnvVar[]
  networks: string[]
  attach_networks: boolean
  create_network?: boolean
  /** Подключать общую сеть кластера. Отсутствие поля = да. */
  attach_shared?: boolean
}

// --- Stacks ---

export type StackStatus = 'running' | 'partial' | 'stopped' | 'error' | 'unknown'

export interface Stack {
  id: number
  space_id: number
  space_slug: string
  node_id: number
  node_name?: string
  name: string
  slug: string
  project: string
  compose: string
  env: EnvVar[] | null
  auto_update: boolean
  status: StackStatus
  services: string[] | null
  running: number
  total: number
  last_deployed_at: string | null
  created_at: string
  updated_at: string
}

export interface StackCreatePayload {
  space_id: number
  name: string
  /** Необязателен: если не передан, бэкенд подставит рабочую заготовку. */
  compose?: string
  env: EnvVar[]
  auto_update: boolean
  node_id?: number
}

export interface StackUpdatePayload {
  name?: string
  compose?: string
  env?: EnvVar[]
  auto_update?: boolean
  space_id?: number
  node_id?: number
}

export interface ValidateResult {
  valid: boolean
  error: string
  services: string[] | null
  rendered: string
}

export interface RenderedCompose {
  compose: string
  env: string
}

export type ServiceHealth = 'healthy' | 'unhealthy' | 'starting' | 'none'

export interface StackService {
  name: string
  image: string
  ports: string[] | null
  has_host_ports: boolean
  rolling_capable: boolean
  replicas: number
  health: ServiceHealth
}

export type StackAction =
  | 'up'
  | 'down'
  | 'stop'
  | 'start'
  | 'restart'
  | 'recreate'
  | 'pull'
  | 'update'
  | 'rolling'

export interface ActionResponse {
  deployment_id: number
}

// --- Deployments ---

export type DeploymentStatus = 'running' | 'success' | 'failed'

export interface Deployment {
  id: number
  stack_id: number
  stack_name: string
  kind: string
  status: DeploymentStatus
  log: string
  error: string
  started_at: string
  finished_at: string | null
  duration_ms: number
}

// --- Containers ---

export interface ContainerPort {
  host: number
  container: number
  proto: string
}

export interface Container {
  id: string
  name: string
  image: string
  image_id: string
  service: string
  project: string
  state: string
  status: string
  health: ServiceHealth
  created: string
  ports: ContainerPort[] | null
  networks: string[] | null
  update_available: boolean
  inspect?: unknown
}

export type ContainerAction = 'restart' | 'stop' | 'start' | 'kill'

// --- Networks ---

export interface DockerNetwork {
  id: string
  name: string
  driver: string
  scope: string
  subnet: string
  managed: boolean
  internal: boolean
  containers: number
  in_use_by: string[] | null
}

export interface NetworkPayload {
  name: string
  driver: string
  subnet: string
  internal: boolean
  attachable: boolean
}

// --- Usage ---

export interface StatSample {
  cpu: number
  mem: number
  mem_limit: number
  net_rx: number
  net_tx: number
  blk_read: number
  blk_write: number
  pids: number
}

export interface ContainerUsage {
  id: string
  name: string
  project: string
  service: string
  state: string
  health: string
  stats: StatSample | null
  error?: string
}

export interface NodeUsage {
  node_id: number
  node_name: string
  containers: ContainerUsage[]
  error?: string
}

// --- Firewall ---

export interface FirewallRule {
  id: number
  /** 0 — правило применяется на всех узлах. */
  node_id: number
  action: 'allow' | 'deny'
  proto: 'tcp' | 'udp' | 'any'
  port: string
  source: string
  comment: string
  disabled: boolean
}

/** Пресет — набор правил, который включается сразу на нескольких узлах. */
export interface FirewallPreset {
  id: number
  name: string
  description: string
  /** Если задано, перекрывает политику узла; из нескольких пресетов побеждает deny. */
  default_incoming: '' | 'allow' | 'deny'
  /** Заготовка, созданная Dockster при первом запуске. */
  builtin: boolean
  rules: FirewallRule[]
}

export interface NodeFirewall {
  node_id: number
  enabled: boolean
  /** Пусто — берётся политика пресетов, а затем общая. */
  default_incoming: '' | 'allow' | 'deny'
  backend: '' | 'iptables' | 'ufw'
  /** Идентификаторы применяемых пресетов, в порядке применения. */
  presets: number[]
  /** Правила, которые касаются только этого узла. */
  rules: FirewallRule[]
}

export interface FirewallConfig {
  enabled: boolean
  default_incoming: 'allow' | 'deny'
  auto_bypass: boolean
  ssh_port: number
  /** Общие правила: node_id = 0 — на всех узлах, иначе только на своём. */
  rules: FirewallRule[]
  /** Библиотека пресетов. */
  presets: FirewallPreset[]
  presets_seeded?: boolean
  /** Узлы, на которых фаервол включён; остальных Dockster не касается. */
  nodes: NodeFirewall[]
}

export interface FirewallState {
  available: boolean
  applied: boolean
  backend: string
  chain: string
  rules: number
  dump: string
  ufw?: string
  error?: string
}

export interface FirewallNodeStatus {
  node_id: number
  name: string
  state: FirewallState | null
  error?: string
}

export interface FirewallInfo {
  config: FirewallConfig
  nodes: FirewallNodeStatus[]
}

export interface FirewallApplyResult {
  log: string[]
  nodes: FirewallNodeStatus[]
  error?: string
}

// --- Registries ---

export interface Registry {
  id: number
  name: string
  url: string
  username: string
  created_at: string
  logged_in: boolean
  last_error?: string
}

export interface RegistryPayload {
  name: string
  url: string
  username: string
  /** Пустая строка при обновлении означает «оставить прежний пароль». */
  password: string
}

// --- Volumes ---

export interface DockerVolume {
  name: string
  driver: string
  mountpoint: string
  created: string
  /** -1, когда демон не отдал данные об использовании. */
  size: number
  managed: boolean
  in_use_by: string[] | null
}

export interface VolumePayload {
  name: string
  driver?: string
}

// --- Nodes ---

export type NodeStatus = 'online' | 'offline' | 'error'

/** Способ входа на машину узла по SSH. Пусто — доступ не сохранён. */
export type SSHAuth = '' | 'password' | 'key' | 'managed'

export interface ClusterNode {
  id: number
  name: string
  slug: string
  local: boolean
  /** master у локального узла, agent у остальных: узлы отличаются только этим. */
  role: 'master' | 'agent'
  endpoint: string
  description: string
  wg_enabled: boolean
  wg_address: string
  wg_public_key: string
  wg_endpoint: string
  wg_port: number
  docker_subnet: string
  cf_tunnel_id: string
  cf_tunnel_name: string
  ssh_host: string
  ssh_port: number
  ssh_user: string
  ssh_auth: SSHAuth
  has_ssh: boolean
  /** Dockster держит вход на машину под своим контролем: ключи из настроек, пароль выключен. */
  manage_ssh: boolean
  status: NodeStatus
  version: string
  /** Последняя доступная версия образа; пусто — узнать её не удалось. */
  latest_version: string
  outdated: boolean
  docker_version: string
  last_error: string
  last_seen: string | null
  created_at: string
  updated_at: string
  stacks: number
  containers: number
}

export interface NodePayload {
  name: string
  endpoint: string
  token: string
  description?: string
  wg_enabled?: boolean
  wg_endpoint?: string
  wg_port?: number
  wg_address?: string
  docker_subnet?: string
  ssh_host?: string
  ssh_port?: number
  ssh_user?: string
  /** null/undefined — не трогать сохранённый доступ; '' — стереть его. */
  ssh_auth?: SSHAuth
  ssh_password?: string
  ssh_key?: string
  /** null/undefined — не трогать текущее состояние управления SSH. */
  manage_ssh?: boolean
}

export interface MeshApplyResult {
  ok: boolean
  log: string
}

// --- Установка узлов ---

/** Скрипт полной установки узла и то, что нужно вставить в панель. */
export interface BootstrapInfo {
  script: string
  token: string
  image: string
  port: number
  data_dir: string
  container: string
  /** Короткая команда для машины, где docker уже стоит. */
  command: string
}

export interface ProvisionPayload {
  name: string
  description?: string
  host: string
  ssh_port?: number
  user?: string
  auth: 'password' | 'key' | 'managed'
  password?: string
  private_key?: string
  passphrase?: string
  save_credentials?: boolean
  agent_port?: number
  endpoint?: string
  token?: string
  image?: string
  wg_enabled?: boolean
  wg_endpoint?: string
  wg_port?: number
}

export interface ProvisionResult {
  node: ClusterNode
  log: string[]
  host_key: string
  endpoint: string
}

// --- Управление SSH-доступом ---

/** Публичный ключ пользователя, который Dockster кладёт на машины управляемых узлов. */
export interface SSHPubKey {
  id: number
  name: string
  key: string
  fingerprint?: string
  created_at: string
}

export interface SSHPubKeyPayload {
  name: string
  /** Пустая строка при обновлении означает «менять только название». */
  key: string
}

/** Результат применения политики доступа на машине узла. */
export interface SSHAccessResult {
  node_id: number
  node: string
  managed: boolean
  log: string[]
  error?: string
}

// --- Версия и обновление узлов ---

export interface VersionInfo {
  current: string
  latest: string
  outdated: boolean
  source?: string
  error?: string
  checked_at?: string
}

/** Что ответил узел на команду обновления. */
export interface NodeUpdateResult {
  /** true — помощник запущен и контейнер узла вот-вот пересоздастся. */
  started: boolean
  image: string
  container: string
  message: string
  log: string[]
}

/** Ключ, которым панель ходит на новые машины. */
export interface SSHKeyInfo {
  public_key: string
  fingerprint: string
  comment: string
  created_at: string
  exists: boolean
}

// --- Перенос стеков ---

export interface MigrationStep {
  stack_id: number
  stack_name: string
  space_name: string
  from_node_id: number
  from_node: string
  /** Стеки, которые должны переехать раньше этого. */
  depends_on: string[] | null
  /** В самом стеке есть depends_on между сервисами — их соблюдает compose. */
  internal_deps: boolean
  order: number
  deployment_id?: number
}

export interface MigrationPlan {
  target_node_id: number
  target_node: string
  steps: MigrationStep[]
  skipped: string[]
  warnings: string[]
}

// --- Перенос роли мастера ---

export interface HandoverPayload {
  target_node_id: number
  /** Адрес, по которому новый мастер будет обращаться к этой машине. */
  master_endpoint: string
  agent_token?: string
  stop_stacks?: boolean
}

export interface HandoverState {
  running: boolean
  target_node_id: number
  target_node: string
  target_url: string
  started_at: string | null
  finished_at: string | null
  error?: string
  log: string[]
}

// --- API-токены ---

export interface ApiToken {
  id: number
  name: string
  prefix: string
  scopes: string[]
  created_at: string
  last_used_at: string | null
  expires_at: string | null
}

export interface ApiTokenPayload {
  name: string
  scopes: string[]
  expires_days: number
}

export interface ApiTokenCreated {
  token: string
  item: ApiToken
}

// --- Images ---

export interface DockerImage {
  id: string
  tags: string[] | null
  size: number
  created: string
  used: boolean
}

export interface PruneResult {
  reclaimed: number
}

/** Что образ объявляет о себе: порты и точки монтирования. */
export interface ImageInfo {
  ref: string
  exposed_ports: string[] | null
  volumes: string[] | null
}

// --- System ---

export interface SystemInfo {
  docker_version: string
  compose_version: string
  containers: { running: number; total: number }
  images: number
  cpu: number
  mem_total: number
  os: string
  dockster_version: string
  data_dir: string
}

export interface SystemStats {
  cpu_percent: number
  mem_used: number
  mem_total: number
  containers_running: number
}

export interface DockerEvent {
  type: string
  action: string
  id: string
  name: string
}

export interface Settings {
  shared_network: string
  auto_update_cron: string
  log_tail: number
  /** Адрес прослушивания панели; применяется после перезапуска. */
  listen: string
  /** Домен, по которому панель публикуется через cloudflared. */
  panel_hostname: string
  /** Адрес панели для туннеля; пусто — Dockster определит сам. */
  panel_target: string
  /** Образ, которым поднимаются новые узлы. */
  node_image: string
  /** Порт, который агент занимает на новой машине. */
  agent_port: number
  /** Секунды ожидания healthy при плавном обновлении. */
  rolling_timeout?: number
}

// --- Cloudflare ---

export type CFMode = 'api' | 'token' | 'off'

/** Состояние туннеля одного узла кластера: домены публикует та машина, где живёт стек. */
export interface CFNodeTunnel {
  node_id: number
  node_name: string
  local: boolean
  tunnel_id: string
  tunnel_name: string
  /** healthy | down | inactive | unknown */
  status: string
  connections: number
  /** Сколько маршрутов обслуживает этот узел. */
  routes: number
  cloudflared_running: boolean
  error?: string
}

export interface CFStatus {
  /** Хотя бы один узел публикует домены. */
  configured: boolean
  /** Токен сохранён: настройка начата, но туннель мог быть ещё не выбран. */
  has_token: boolean
  mode: CFMode
  account_id: string
  account_name: string
  /** Туннели по узлам — основной источник правды в кластерной модели. */
  nodes: CFNodeTunnel[]
  /** Сводка по первому найденному туннелю; оставлено для общего блока состояния. */
  tunnel: {
    id: string
    name: string
    status: 'healthy' | 'down' | 'unknown'
    connections: number
  } | null
  cloudflared: {
    running: boolean
    container_id: string
    image: string
    version: string
  } | null
  routes_count: number
}

export interface CFAccount {
  id: string
  name: string
}

export interface CFVerifyResult {
  ok: boolean
  accounts: CFAccount[] | null
}

export interface CFZone {
  id: string
  name: string
  status: string
}

export interface CFTunnel {
  id: string
  name: string
  status: string
  created_at: string
  connections: number
}

export interface CFRoute {
  id: number
  hostname: string
  zone_id: string
  zone_name: string
  stack_id: number
  stack_name: string
  service: string
  port: number
  scheme: string
  path: string
  target: string
  dns_ok: boolean
  created_at: string
}

export interface CFRoutePayload {
  hostname: string
  zone_id: string
  stack_id: number
  service: string
  port: number
  scheme: string
  path: string
  create_dns: boolean
}

export interface CFConfigPayload {
  mode: CFMode
  api_token?: string
  account_id?: string
  tunnel_token?: string
}

export interface CFApplyResult {
  ok: boolean
  log: string
}

export interface CFConfigPreview {
  config: string
}

// --- Резервные копии ---

export type BackupDestType = 'sftp' | 's3' | 'local'

/** Настройки хранилища. Секреты сюда не приходят — вместо них флаги has_*. */
export interface BackupSpec {
  type: BackupDestType
  host?: string
  port?: number
  user?: string
  dir?: string
  endpoint?: string
  bucket?: string
  region?: string
  access_key?: string
  prefix?: string
  path_style?: boolean
}

/** Назначение: куда, что и как часто складывать копии. */
export interface BackupDest {
  id: number
  name: string
  type: BackupDestType
  enabled: boolean
  include_config: boolean
  include_volumes: boolean
  /** Интервал («6h», «1d») либо cron из пяти полей; пусто — только вручную. */
  schedule: string
  keep_days: number
  keep_count: number
  spec: BackupSpec
  last_run_at: string | null
  last_status: string
  last_error: string
  created_at: string
  updated_at: string
  /** Вычисляемые поля. */
  next_run_at?: string | null
  schedule_human?: string
  target?: string
  has_password: boolean
  has_private_key: boolean
  has_secret_key: boolean
  running: boolean
}

export interface BackupDestPayload {
  name: string
  type: BackupDestType
  enabled?: boolean
  include_config?: boolean
  include_volumes?: boolean
  schedule?: string
  keep_days?: number
  keep_count?: number
  host?: string
  port?: number
  user?: string
  /** Пустая строка означает «оставить сохранённый секрет». */
  password?: string
  private_key?: string
  dir?: string
  endpoint?: string
  bucket?: string
  region?: string
  access_key?: string
  secret_key?: string
  prefix?: string
  path_style?: boolean
}

export interface BackupArtifact {
  name: string
  size: number
  created_at: string
}

/** Копии одного назначения; error заполняется, если хранилище не ответило. */
export interface BackupArtifacts {
  dest_id: number
  dest_name: string
  target: string
  error?: string
  items: BackupArtifact[]
}

export interface BackupRun {
  id: number
  dest_id: number
  dest_name?: string
  /** manual | scheduled | restore */
  kind: string
  /** running | success | failed */
  status: string
  artifact: string
  size: number
  volumes: number
  config: boolean
  log: string
  error: string
  started_at: string
  finished_at: string | null
  duration_ms: number
}

export interface BackupCheckResult {
  ok: boolean
  error?: string
}

export interface BackupRunStarted {
  run_id: number
}

export interface BackupRestorePayload {
  dest_id: number
  artifact: string
  /** Что раскатывать; не указано — всё, что есть в копии. */
  config?: boolean
  volumes?: boolean
  /** Не гасить стеки перед восстановлением томов. */
  keep_stacks?: boolean
}

// ---------------------------------------------------------------- сети кластера

/** Сеть на одном узле: что есть в docker и что выделил Dockster. */
export interface ClusterNetworkNode {
  node_id: number
  node_name: string
  /** Сеть существует в docker этого узла. */
  present: boolean
  /** Фактическая подсеть и выделенная Dockster. */
  subnet: string
  planned: string
  /** Адрес резолвера кластера внутри этой сети. */
  resolver: string
  containers: number
  /** На узле есть стеки, которым сеть нужна. */
  in_use: boolean
  driver: string
  managed: boolean
  error?: string
}

/** Сеть кластера: имя одно, на каждом узле — своя подсеть. */
export interface ClusterNetwork {
  name: string
  /** Сеть растянута на несколько узлов. */
  cluster: boolean
  /** Кластерный режим включён вручную, а не автоматикой. */
  declared: boolean
  nodes: ClusterNetworkNode[]
  /** Пересечение подсетей и прочее, из-за чего связность не заработает. */
  warning?: string
}

export interface ClusterNetworkPayload {
  name: string
  driver?: string
  subnet?: string
  gateway?: string
  internal?: boolean
  /** Узлы, на которых завести сеть (0 — узел мастера). */
  nodes?: number[]
  /** Объявить сеть кластерной сразу, не дожидаясь второго узла. */
  cluster?: boolean
}

export interface NetworkApplyResult {
  log: string[]
  networks: number
  records: number
}

export interface ClusterDNSRecord {
  name: string
  ip: string
}

export interface ClusterDNSNode {
  node_id: number
  node_name: string
  state: {
    running: boolean
    addr: string
    records: number
    upstream: string[]
    error?: string
  } | null
  error?: string
}

export interface ClusterDNSInfo {
  records: ClusterDNSRecord[]
  nodes: ClusterDNSNode[]
}
