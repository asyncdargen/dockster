// Типизированные вызовы всех эндпоинтов из docs/API.md

import { http } from './client'
import type {
  ActionResponse,
  ApiToken,
  ApiTokenCreated,
  ApiTokenPayload,
  AuthState,
  BootstrapInfo,
  CFApplyResult,
  CFConfigPayload,
  CFConfigPreview,
  CFRoute,
  CFRoutePayload,
  CFStatus,
  CFTunnel,
  CFVerifyResult,
  CFZone,
  ClusterDNSInfo,
  ClusterNetwork,
  ClusterNetworkPayload,
  ClusterNode,
  Container,
  ContainerUsage,
  NodeUsage,
  ContainerAction,
  Deployment,
  DockerImage,
  DockerNetwork,
  DockerVolume,
  FirewallApplyResult,
  FirewallConfig,
  FirewallInfo,
  HandoverPayload,
  HandoverState,
  ImageInfo,
  MeshApplyResult,
  MigrationPlan,
  NetworkApplyResult,
  NetworkPayload,
  NodePayload,
  NodeUpdateResult,
  OkResponse,
  PruneResult,
  ProvisionPayload,
  ProvisionResult,
  RenderedCompose,
  Settings,
  SSHAccessResult,
  SSHKeyInfo,
  SSHPubKey,
  SSHPubKeyPayload,
  Space,
  SpacePayload,
  Registry,
  RegistryPayload,
  VolumePayload,
  Stack,
  StackAction,
  StackCreatePayload,
  StackService,
  StackUpdatePayload,
  SystemInfo,
  ValidateResult,
  VersionInfo,
} from './types'
import type {
  BackupArtifacts,
  BackupCheckResult,
  BackupDest,
  BackupDestPayload,
  BackupRestorePayload,
  BackupRun,
  BackupRunStarted,
} from './types'

export const api = {
  auth: {
    state: () => http.get<AuthState>('/auth/state'),
    setup: (username: string, password: string) =>
      http.post<OkResponse>('/auth/setup', { username, password }),
    login: (username: string, password: string) =>
      http.post<OkResponse>('/auth/login', { username, password }),
    logout: () => http.post<OkResponse>('/auth/logout'),
    changePassword: (old_password: string, new_password: string) =>
      http.post<OkResponse>('/auth/password', { old_password, new_password }),
  },

  spaces: {
    list: () => http.get<Space[]>('/spaces'),
    get: (id: number) => http.get<Space>(`/spaces/${id}`),
    create: (payload: SpacePayload) => http.post<Space>('/spaces', payload),
    update: (id: number, payload: Partial<SpacePayload>) =>
      http.put<Space>(`/spaces/${id}`, payload),
    remove: (id: number, purge = false) =>
      http.del<OkResponse>(`/spaces/${id}`, purge ? { purge: 1 } : undefined),
  },

  stacks: {
    list: (spaceId?: number) =>
      http.get<Stack[]>('/stacks', spaceId ? { space_id: spaceId } : undefined),
    get: (id: number) => http.get<Stack>(`/stacks/${id}`),
    create: (payload: StackCreatePayload) => http.post<Stack>('/stacks', payload),
    update: (id: number, payload: StackUpdatePayload) => http.put<Stack>(`/stacks/${id}`, payload),
    remove: (id: number, purge = false) =>
      http.del<OkResponse>(`/stacks/${id}`, purge ? { purge: 1 } : undefined),
    validate: (id: number, compose: string) =>
      http.post<ValidateResult>(`/stacks/${id}/validate`, { compose }),
    rendered: (id: number) => http.get<RenderedCompose>(`/stacks/${id}/rendered`),
    containers: (id: number) => http.get<Container[]>(`/stacks/${id}/containers`),
    services: (id: number) => http.get<StackService[]>(`/stacks/${id}/services`),
    routes: (id: number) => http.get<CFRoute[]>(`/stacks/${id}/routes`),
    action: (id: number, action: StackAction, services?: string[]) =>
      http.post<ActionResponse>(
        `/stacks/${id}/actions/${action}`,
        services && services.length ? { services } : {},
      ),
    migrate: (id: number, nodeId: number) =>
      http.post<{ deployment_id: number }>(`/stacks/${id}/migrate`, { node_id: nodeId }),
    /** Порядок массового переноса без запуска: зависимости едут первыми. */
    migrationPlan: (stackIds: number[], nodeId: number) =>
      http.post<MigrationPlan>('/stacks/migrate/plan', { stack_ids: stackIds, node_id: nodeId }),
    /** Переносит несколько стеков подряд, соблюдая зависимости. */
    migrateMany: (stackIds: number[], nodeId: number) =>
      http.post<MigrationPlan>('/stacks/migrate', { stack_ids: stackIds, node_id: nodeId }),
    rollingService: (id: number, service: string) =>
      http.post<ActionResponse>(`/stacks/${id}/services/${encodeURIComponent(service)}/rolling`),
  },

  deployments: {
    list: (params: { stack_id?: number; limit?: number } = {}) =>
      http.get<Deployment[]>('/deployments', params),
    get: (id: number) => http.get<Deployment>(`/deployments/${id}`),
    streamPath: (id: number) => `/deployments/${id}/stream`,
  },

  containers: {
    list: (params: { stack_id?: number; all?: boolean } = {}) =>
      http.get<Container[]>('/containers', {
        stack_id: params.stack_id,
        all: params.all ? 1 : undefined,
      }),
    get: (id: string) => http.get<Container>(`/containers/${id}`),
    action: (id: string, action: ContainerAction) =>
      http.post<OkResponse>(`/containers/${id}/${action}`),
    remove: (id: string) => http.del<OkResponse>(`/containers/${id}`),
    logsPath: (id: string, tail = 200, follow = true) =>
      `/containers/${id}/logs?tail=${tail}&follow=${follow ? 1 : 0}`,
    statsPath: (id: string) => `/containers/${id}/stats`,
    /** Снимок потребления: по стеку либо по всем узлам кластера. */
    usage: (stackId?: number) =>
      stackId
        ? http.get<ContainerUsage[]>(`/containers/usage?stack_id=${stackId}`)
        : http.get<NodeUsage[]>('/containers/usage'),
  },

  networks: {
    list: () => http.get<DockerNetwork[]>('/networks'),
    create: (payload: NetworkPayload) => http.post<DockerNetwork>('/networks', payload),
    remove: (name: string) => http.del<OkResponse>(`/networks/${encodeURIComponent(name)}`),
  },

  /** Сети кластера: обзор по узлам, кластерный режим и общая таблица имён. */
  clusterNetworks: {
    /** Сети конкретного узла; 0 — узел мастера. */
    list: (nodeId = 0) => http.get<DockerNetwork[]>('/networks', { node_id: nodeId }),
    /** Сети всех узлов сразу: где есть, какие подсети выделены, где пересекаются. */
    overview: () => http.get<ClusterNetwork[]>('/networks/cluster'),
    create: (payload: ClusterNetworkPayload) => http.post<{ name: string }>('/networks', payload),
    /** Без узла сеть удаляется со всех узлов, где она есть. */
    remove: (name: string, nodeId?: number) =>
      http.del<OkResponse>(
        `/networks/${encodeURIComponent(name)}`,
        nodeId === undefined ? undefined : { node_id: nodeId },
      ),
    /** Включает или выключает кластерный режим руками. */
    setCluster: (name: string, cluster: boolean, nodes: number[]) =>
      http.put<OkResponse>(`/networks/${encodeURIComponent(name)}/cluster`, { cluster, nodes }),
    /** Раскладывает кластерные сети по узлам и обновляет таблицу имён. */
    apply: () => http.post<NetworkApplyResult>('/networks/apply', {}),
    dns: () => http.get<ClusterDNSInfo>('/networks/dns'),
  },

  firewall: {
    get: () => http.get<FirewallInfo>('/firewall'),
    save: (cfg: FirewallConfig) => http.put<FirewallConfig>('/firewall', cfg),
    apply: () => http.post<FirewallApplyResult>('/firewall/apply', {}),
    preview: (nodeId: number) => http.get<{ script: string }>(`/firewall/preview?node_id=${nodeId}`),
    installUfw: (nodeId: number) =>
      http.post<{ log: string }>('/firewall/install-ufw', { node_id: nodeId }),
  },

  registries: {
    list: () => http.get<Registry[]>('/registries'),
    create: (payload: RegistryPayload) => http.post<Registry>('/registries', payload),
    update: (id: number, payload: RegistryPayload) =>
      http.put<OkResponse>(`/registries/${id}`, payload),
    remove: (id: number) => http.del<OkResponse>(`/registries/${id}`),
    /** Повторяет docker login во всех реестрах на всех узлах. */
    login: () => http.post<Registry[]>('/registries/login', {}),
  },

  volumes: {
    list: () => http.get<DockerVolume[]>('/volumes'),
    create: (payload: VolumePayload) => http.post<{ name: string }>('/volumes', payload),
    remove: (name: string, force = false) =>
      http.del<OkResponse>(`/volumes/${encodeURIComponent(name)}${force ? '?force=1' : ''}`),
  },

  images: {
    list: () => http.get<DockerImage[]>('/images'),
    inspect: (ref: string) => http.get<ImageInfo>(`/images/inspect?ref=${encodeURIComponent(ref)}`),
    prune: (dangling = true) => http.post<PruneResult>('/images/prune', { dangling }),
  },

  nodes: {
    list: () => http.get<ClusterNode[]>('/nodes'),
    create: (payload: NodePayload) => http.post<ClusterNode>('/nodes', payload),
    update: (id: number, payload: NodePayload) => http.put<ClusterNode>(`/nodes/${id}`, payload),
    remove: (id: number) => http.del<OkResponse>(`/nodes/${id}`),
    probe: (id: number) => http.post<ClusterNode>(`/nodes/${id}/probe`),
    applyMesh: () => http.post<MeshApplyResult>('/nodes/mesh/apply'),
    /** Скрипт полной установки узла: докер, образ, контейнер агента. */
    bootstrap: (params: { token?: string; port?: number; image?: string } = {}) =>
      http.get<BootstrapInfo>('/nodes/bootstrap', params),
    /** Ставит узел на машину по SSH и сразу добавляет его в кластер. */
    provision: (payload: ProvisionPayload) => http.post<ProvisionResult>('/nodes/provision', payload),
    sshKey: () => http.get<SSHKeyInfo>('/nodes/ssh-key'),
    generateSshKey: () => http.post<SSHKeyInfo>('/nodes/ssh-key'),
    /** Тянет свежий образ Dockster на узле и пересоздаёт его контейнер. */
    updateVersion: (id: number, image?: string) =>
      http.post<NodeUpdateResult>(`/nodes/${id}/update`, image ? { image } : {}),
    /** Приводит SSH на машине узла к состоянию, заданному флагом «управлять доступом». */
    applySshAccess: (id: number) => http.post<SSHAccessResult>(`/nodes/${id}/ssh-access`),
  },

  /** Публичные ключи, которые Dockster раскладывает по машинам управляемых узлов. */
  sshKeys: {
    list: () => http.get<SSHPubKey[]>('/ssh-keys'),
    create: (payload: SSHPubKeyPayload) => http.post<SSHPubKey>('/ssh-keys', payload),
    update: (id: number, payload: SSHPubKeyPayload) =>
      http.put<OkResponse>(`/ssh-keys/${id}`, payload),
    remove: (id: number) => http.del<OkResponse>(`/ssh-keys/${id}`),
  },

  cluster: {
    handoverState: () => http.get<HandoverState>('/cluster/handover'),
    /** Переносит роль мастера на другой узел; лог идёт потоком. */
    handover: (payload: HandoverPayload) => http.post<HandoverState>('/cluster/handover', payload),
    handoverStreamPath: () => '/cluster/handover/stream',
  },

  tokens: {
    list: () => http.get<ApiToken[]>('/tokens'),
    create: (payload: ApiTokenPayload) => http.post<ApiTokenCreated>('/tokens', payload),
    remove: (id: number) => http.del<OkResponse>(`/tokens/${id}`),
  },

  system: {
    info: () => http.get<SystemInfo>('/system/info'),
    /** Своя версия и последняя доступная; refresh обходит получасовой кэш. */
    version: (refresh = false) =>
      http.get<VersionInfo>('/system/version', refresh ? { refresh: 1 } : undefined),
    statsPath: () => '/system/stats',
    eventsPath: () => '/system/events',
    settings: () => http.get<Settings>('/settings'),
    updateSettings: (payload: Partial<Settings>) => http.put<Settings>('/settings', payload),
  },

  cloudflare: {
    status: () => http.get<CFStatus>('/cloudflare/status'),
    setConfig: (payload: CFConfigPayload) => http.put<OkResponse>('/cloudflare/config', payload),
    verify: (api_token: string) =>
      http.post<CFVerifyResult>('/cloudflare/verify', { api_token }),
    zones: () => http.get<CFZone[]>('/cloudflare/zones'),
    tunnels: () => http.get<CFTunnel[]>('/cloudflare/tunnels'),
    /** Создаёт туннель в Cloudflare и сразу закрепляет его за узлом. */
    createTunnel: (nodeId: number, name?: string) =>
      http.post<CFStatus>('/cloudflare/tunnels', { name: name ?? '', node_id: nodeId }),
    /** Закрепляет существующий туннель за узлом. */
    selectTunnel: (id: string, nodeId: number) =>
      http.post<CFStatus>(`/cloudflare/tunnels/${id}/select`, { node_id: nodeId }),
    /** Снимает туннель с узла; в Cloudflare туннель остаётся. */
    detachNode: (nodeId: number) => http.post<CFStatus>(`/cloudflare/nodes/${nodeId}/detach`),
    removeTunnel: (id: string) => http.del<OkResponse>(`/cloudflare/tunnels/${id}`),
    routes: () => http.get<CFRoute[]>('/cloudflare/routes'),
    createRoute: (payload: CFRoutePayload) => http.post<CFRoute>('/cloudflare/routes', payload),
    updateRoute: (id: number, payload: Partial<CFRoutePayload>) =>
      http.put<CFRoute>(`/cloudflare/routes/${id}`, payload),
    removeRoute: (id: number, deleteDns = false) =>
      http.del<OkResponse>(`/cloudflare/routes/${id}`, deleteDns ? { delete_dns: 1 } : undefined),
    apply: () => http.post<CFApplyResult>('/cloudflare/apply'),
    restart: () => http.post<OkResponse>('/cloudflare/restart'),
    logsPath: () => '/cloudflare/logs',
    configPreview: (nodeId?: number) =>
      http.get<CFConfigPreview>(
        '/cloudflare/config-preview',
        nodeId ? { node_id: nodeId } : undefined,
      ),
  },

  /** Резервные копии: назначения, прогоны и восстановление. */
  backups: {
    destinations: () => http.get<BackupDest[]>('/backups/destinations'),
    create: (payload: BackupDestPayload) =>
      http.post<BackupDest>('/backups/destinations', payload),
    update: (id: number, payload: BackupDestPayload) =>
      http.put<BackupDest>(`/backups/destinations/${id}`, payload),
    remove: (id: number) => http.del<OkResponse>(`/backups/destinations/${id}`),
    /** Проверяет доступ к хранилищу; ошибка приходит в теле, а не кодом ответа. */
    check: (id: number) => http.post<BackupCheckResult>(`/backups/destinations/${id}/check`),
    /** Снимает копию прямо сейчас; лог смотрится потоком по run_id. */
    run: (id: number) => http.post<BackupRunStarted>(`/backups/destinations/${id}/run`),
    /** Копии, лежащие в хранилищах; без dest_id — по всем назначениям. */
    artifacts: (destId?: number) =>
      http.get<BackupArtifacts[]>('/backups/artifacts', destId ? { dest_id: destId } : undefined),
    removeArtifact: (destId: number, name: string) =>
      http.del<OkResponse>('/backups/artifacts', { dest_id: destId, name }),
    restore: (payload: BackupRestorePayload) =>
      http.post<BackupRunStarted>('/backups/restore', payload),
    runs: (params: { dest_id?: number; limit?: number } = {}) =>
      http.get<BackupRun[]>('/backups/runs', params),
    getRun: (id: number) => http.get<BackupRun>(`/backups/runs/${id}`),
    runStreamPath: (id: number) => `/backups/runs/${id}/stream`,
  },
}

export { ApiError, errorMessage } from './client'
export type * from './types'
