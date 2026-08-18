<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import {
  AlertTriangle,
  CheckCircle2,
  Cloud,
  ExternalLink,
  FileCode2,
  Info,
  Link2Off,
  Pencil,
  Plus,
  RefreshCw,
  RotateCw,
  Server,
  Settings2,
  Trash2,
  Upload,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import TabsNav from '@/components/ui/TabsNav.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import LogViewer from '@/components/ui/LogViewer.vue'
import YamlEditor from '@/components/ui/YamlEditor.vue'
import CloudflareSetup from '@/components/cloudflare/CloudflareSetup.vue'
import RouteFormModal from '@/components/cloudflare/RouteFormModal.vue'
import { api, errorMessage } from '@/api'
import type { CFNodeTunnel, CFRoute, ClusterNode } from '@/api/types'
import type { SseConnection } from '@/api/sse'
import { useCloudflareStore } from '@/stores/cloudflare'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { usePolling } from '@/composables/usePolling'
import { useSse } from '@/composables/useSse'
import { formatDate, shortId } from '@/utils/format'

const cf = useCloudflareStore()
const toasts = useToastStore()
const confirm = useConfirmStore()
const sse = useSse()

const tab = ref('routes')
const editingConfig = ref(false)
const busy = ref('')

const routeModal = ref(false)
const editRoute = ref<CFRoute | null>(null)

const applyLog = ref('')
const applyModal = ref(false)

const configText = ref('')
const configLoading = ref(false)
const configNodeId = ref(0)

/** Узлы кластера: нужны ради слага (имя туннеля по умолчанию) и числа стеков. */
const clusterNodes = ref<ClusterNode[]>([])

const logLines = ref<string[]>([])
let logConn: SseConnection | null = null

const LOG_LIMIT = 5000

const status = computed(() => cf.status)
// Мастер настройки показываем, пока не сохранён токен. Как только он есть, пускаем
// в основной интерфейс — иначе туннель негде закрепить: вкладка «Туннели» живёт там же.
const showSetup = computed(
  () => editingConfig.value || (!status.value?.configured && !status.value?.has_token),
)

const nodes = computed(() => cf.nodes)
const publishing = computed(() => cf.publishingNodes)

/** Суммарное число маршрутов, разложенных по узлам. */
const nodeRoutes = computed(() => nodes.value.reduce((acc, n) => acc + (n.routes ?? 0), 0))

function clusterNode(id: number): ClusterNode | undefined {
  return clusterNodes.value.find((n) => n.id === id)
}

/** Узлы, на которых есть стеки, но туннель не закреплён — их домены опубликовать нельзя. */
const silentNodes = computed(() =>
  nodes.value.filter((n) => !n.tunnel_id && (clusterNode(n.node_id)?.stacks ?? 0) > 0),
)

/** Ни один узел ничего не публикует — привязывать домены пока некуда. */
const needsTunnel = computed(
  () => !!status.value?.has_token && status.value?.mode === 'api' && !publishing.value.length,
)

// Без туннеля список маршрутов бесполезен — открываем сразу вкладку с туннелями.
watch(needsTunnel, (v) => {
  if (v && tab.value === 'routes') tab.value = 'tunnels'
})

const modeLabel = computed(() => {
  switch (status.value?.mode) {
    case 'api':
      return 'API-токен'
    case 'token':
      return 'Токен туннеля'
    default:
      return 'не настроен'
  }
})

const tabs = computed(() => [
  { key: 'routes', label: 'Маршруты', badge: cf.routes.length },
  { key: 'tunnels', label: 'Туннели', badge: nodes.value.length },
  { key: 'config', label: 'Конфигурация' },
  { key: 'logs', label: 'Логи' },
])

const sortedRoutes = computed(() =>
  cf.routes.slice().sort((a, b) => a.hostname.localeCompare(b.hostname)),
)

async function loadNodes(): Promise<void> {
  try {
    clusterNodes.value = (await api.nodes.list()) ?? []
  } catch {
    // список узлов вторичен — без него просто не будет слага в имени туннеля
  }
}

async function loadAll(): Promise<void> {
  try {
    await Promise.all([cf.fetchAll(), loadNodes()])
  } catch (e) {
    toasts.error('Не удалось загрузить данные Cloudflare', errorMessage(e))
  }
}

onMounted(loadAll)
usePolling(() => cf.fetchStatus(), 7000, false)

function onConfigSaved(): void {
  editingConfig.value = false
  void loadAll()
}

// --- Действия над cloudflared ---

async function restart(): Promise<void> {
  busy.value = 'restart'
  try {
    await api.cloudflare.restart()
    toasts.success('cloudflared перезапускается')
    await cf.fetchStatus()
  } catch (e) {
    toasts.error('Не удалось перезапустить cloudflared', errorMessage(e))
  } finally {
    busy.value = ''
  }
}

async function applyConfig(): Promise<void> {
  busy.value = 'apply'
  try {
    const res = await api.cloudflare.apply()
    applyLog.value = res.log || 'Лог пуст'
    applyModal.value = true
    if (res.ok) toasts.success('Конфигурация применена')
    else toasts.error('Применение завершилось с ошибкой', 'Смотрите лог')
    await cf.fetchAll()
    if (tab.value === 'config') await loadConfig()
  } catch (e) {
    toasts.error('Не удалось применить конфигурацию', errorMessage(e))
  } finally {
    busy.value = ''
  }
}

// --- Маршруты ---

function openCreateRoute(): void {
  editRoute.value = null
  routeModal.value = true
}

function openEditRoute(r: CFRoute): void {
  editRoute.value = r
  routeModal.value = true
}

async function removeRoute(r: CFRoute): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить маршрут ${r.hostname}?`,
    text: 'Маршрут исчезнет из ingress-конфигурации после применения.',
    danger: true,
    confirmLabel: 'Удалить',
    checkbox: {
      label: 'Удалить DNS-запись в Cloudflare',
      hint: 'CNAME на туннель будет снят с этого домена.',
      default: true,
    },
  })
  if (!res.ok) return
  try {
    await cf.removeRoute(r.id, res.checked)
    toasts.success('Маршрут удалён', r.hostname)
    await cf.fetchStatus()
  } catch (e) {
    toasts.error('Не удалось удалить маршрут', errorMessage(e))
  }
}

function onRouteSaved(): void {
  void cf.fetchStatus()
}

// --- Туннели узлов ---

/** Имя туннеля по умолчанию — dockster-<слаг узла>. */
function defaultTunnelName(n: CFNodeTunnel): string {
  const slug = clusterNode(n.node_id)?.slug?.trim()
  return `dockster-${slug || n.node_name || n.node_id}`
}

const createModal = ref(false)
const createFor = ref<CFNodeTunnel | null>(null)
const newTunnel = ref('')

function openCreateTunnel(n: CFNodeTunnel): void {
  createFor.value = n
  newTunnel.value = defaultTunnelName(n)
  createModal.value = true
}

async function createTunnel(): Promise<void> {
  const node = createFor.value
  if (!node) return
  const name = newTunnel.value.trim()
  if (!name) {
    toasts.error('Укажите имя туннеля')
    return
  }
  busy.value = 'tunnel-create'
  try {
    await cf.createNodeTunnel(node.node_id, name)
    toasts.success('Туннель создан и закреплён', `${name} → ${node.node_name}`)
    createModal.value = false
    createFor.value = null
  } catch (e) {
    toasts.error('Не удалось создать туннель', errorMessage(e))
  } finally {
    busy.value = ''
  }
}

const selectModal = ref(false)
const selectFor = ref<CFNodeTunnel | null>(null)

async function openSelectTunnel(n: CFNodeTunnel): Promise<void> {
  selectFor.value = n
  selectModal.value = true
  try {
    await cf.fetchTunnels()
  } catch (e) {
    toasts.error('Не удалось получить список туннелей', errorMessage(e))
  }
}

async function selectTunnel(id: string, name: string): Promise<void> {
  const node = selectFor.value
  if (!node) return
  busy.value = `select-${id}`
  try {
    await cf.selectNodeTunnel(node.node_id, id)
    toasts.success('Туннель закреплён за узлом', `${name} → ${node.node_name}`)
    selectModal.value = false
    selectFor.value = null
  } catch (e) {
    toasts.error('Не удалось закрепить туннель', errorMessage(e))
  } finally {
    busy.value = ''
  }
}

async function detachNode(n: CFNodeTunnel): Promise<void> {
  const res = await confirm.ask({
    title: `Открепить туннель от узла «${n.node_name}»?`,
    text:
      'Узел перестанет публиковать свои домены, cloudflared там будет остановлен. ' +
      'В Cloudflare туннель сохранится — его можно закрепить снова.',
    danger: true,
    confirmLabel: 'Открепить',
  })
  if (!res.ok) return
  busy.value = `detach-${n.node_id}`
  try {
    await cf.detachNode(n.node_id)
    toasts.success('Туннель откреплён', n.node_name)
  } catch (e) {
    toasts.error('Не удалось открепить туннель', errorMessage(e))
  } finally {
    busy.value = ''
  }
}

async function removeTunnel(id: string, name: string): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить туннель «${name}»?`,
    text: 'Действие необратимо: туннель будет удалён в Cloudflare и снят со всех узлов.',
    danger: true,
    confirmLabel: 'Удалить',
  })
  if (!res.ok) return
  busy.value = `remove-${id}`
  try {
    await cf.removeTunnel(id)
    toasts.success('Туннель удалён', name)
  } catch (e) {
    toasts.error('Не удалось удалить туннель', errorMessage(e))
  } finally {
    busy.value = ''
  }
}

// --- Конфигурация ---

/** По умолчанию показываем конфиг первого публикующего узла. */
function ensureConfigNode(): void {
  const list = nodes.value
  if (configNodeId.value && list.some((n) => n.node_id === configNodeId.value)) return
  configNodeId.value = publishing.value[0]?.node_id ?? list[0]?.node_id ?? 0
}

async function loadConfig(): Promise<void> {
  ensureConfigNode()
  configLoading.value = true
  try {
    const res = await api.cloudflare.configPreview(configNodeId.value || undefined)
    configText.value = res.config ?? ''
  } catch (e) {
    configText.value = ''
    toasts.error('Не удалось получить конфигурацию', errorMessage(e))
  } finally {
    configLoading.value = false
  }
}

function openNodeConfig(n: CFNodeTunnel): void {
  configNodeId.value = n.node_id
  tab.value = 'config'
  void loadConfig()
}

watch(configNodeId, () => {
  if (tab.value === 'config') void loadConfig()
})

// --- Логи ---

/** Строка приходит либо как {line: "..."}, либо как готовый текст. */
function pushLog(data: unknown, raw: string): void {
  let line = ''
  if (typeof data === 'string') line = data
  else if (data && typeof data === 'object' && 'line' in data)
    line = String((data as { line: unknown }).line ?? '')
  else line = raw
  if (!line) return
  logLines.value.push(line)
  if (logLines.value.length > LOG_LIMIT) {
    logLines.value.splice(0, logLines.value.length - LOG_LIMIT)
  }
}

function openLogs(): void {
  if (logConn) return
  logConn = sse.open(api.cloudflare.logsPath(), {
    on: { log: pushLog, data: pushLog },
    onMessage: pushLog,
  })
}

function closeLogs(): void {
  logConn?.close()
  logConn = null
}

watch(tab, (t) => {
  if (t === 'logs') openLogs()
  else closeLogs()
  if (t === 'config') void loadConfig()
})

// Мастер настройки скрывает вкладки — поток логов при этом не нужен
watch(showSetup, (v) => {
  if (v) closeLogs()
  else if (tab.value === 'logs') openLogs()
})

onBeforeUnmount(closeLogs)
</script>

<template>
  <div>
    <PageHeader title="Cloudflare Tunnel" subtitle="Публикация стеков наружу без открытых портов">
      <template #badge>
        <StatusBadge
          v-if="status?.configured && status.cloudflared"
          :status="status.cloudflared.running ? 'running' : 'stopped'"
          size="xs"
        />
      </template>
      <template #actions>
        <BaseButton size="sm" :loading="cf.loading" @click="loadAll">
          <RefreshCw class="w-4 h-4" />
          Обновить
        </BaseButton>
        <BaseButton
          v-if="status?.configured && !editingConfig"
          size="sm"
          @click="editingConfig = true"
        >
          <Settings2 class="w-4 h-4" />
          Изменить настройки
        </BaseButton>
      </template>
    </PageHeader>

    <LoadingBlock v-if="cf.loading && !status" />

    <CloudflareSetup
      v-else-if="showSetup"
      :status="status"
      @saved="onConfigSaved"
      @cancel="editingConfig = false"
    />

    <template v-else>
      <!-- Статус -->
      <BaseCard title="Состояние">
        <template #actions>
          <BaseButton size="sm" :loading="busy === 'restart'" @click="restart">
            <RotateCw class="w-4 h-4" />
            Перезапустить
          </BaseButton>
          <BaseButton variant="primary" size="sm" :loading="busy === 'apply'" @click="applyConfig">
            <Upload class="w-4 h-4" />
            Применить конфигурацию
          </BaseButton>
        </template>

        <div class="grid grid-cols-2 lg:grid-cols-5 gap-3">
          <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
            <p class="text-[11px] text-faint">Режим</p>
            <p class="text-sm font-medium mt-1">{{ modeLabel }}</p>
          </div>

          <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
            <p class="text-[11px] text-faint">Аккаунт</p>
            <p class="text-sm font-medium mt-1 truncate">
              {{ status?.account_name || status?.account_id || '—' }}
            </p>
          </div>

          <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
            <p class="text-[11px] text-faint">Публикуют узлы</p>
            <p class="text-sm font-medium mt-1">
              {{ publishing.length }}<span class="text-dim"> из {{ nodes.length }}</span>
            </p>
            <p v-if="silentNodes.length" class="text-[11px] mt-0.5" style="color: #eab308">
              {{ silentNodes.length }} со стеками без туннеля
            </p>
          </div>

          <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
            <p class="text-[11px] text-faint">cloudflared (этот сервер)</p>
            <template v-if="status?.cloudflared">
              <div class="mt-1">
                <StatusBadge
                  :status="status.cloudflared.running ? 'running' : 'stopped'"
                  size="xs"
                />
              </div>
              <p class="text-[11px] text-dim mt-1 truncate">
                {{ status.cloudflared.version || status.cloudflared.image }}
              </p>
              <p
                v-if="status.cloudflared.container_id"
                class="font-mono text-[11px] text-faint truncate"
              >
                {{ shortId(status.cloudflared.container_id) }}
              </p>
            </template>
            <p v-else class="text-sm font-medium mt-1">не запущен</p>
          </div>

          <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
            <p class="text-[11px] text-faint">Маршруты</p>
            <p class="text-sm font-medium mt-1">{{ status?.routes_count ?? 0 }}</p>
            <p v-if="nodes.length" class="text-[11px] text-dim mt-0.5">
              разложено по узлам: {{ nodeRoutes }}
            </p>
          </div>
        </div>

        <div
          v-if="silentNodes.length"
          class="mt-3 rounded-lg border p-3 flex items-start gap-3"
          style="border-color: rgba(234, 179, 8, 0.4); background-color: rgba(234, 179, 8, 0.08)"
        >
          <AlertTriangle class="w-4 h-4 shrink-0 mt-0.5" style="color: #eab308" />
          <div class="text-xs leading-relaxed">
            <p class="font-medium" style="color: var(--c-text)">
              Не все узлы со стеками публикуют домены
            </p>
            <p class="text-dim mt-0.5">
              Закрепите туннель за
              {{ silentNodes.map((n) => `«${n.node_name}»`).join(', ') }} — иначе домены стеков,
              работающих там, останутся недоступны снаружи.
            </p>
          </div>
        </div>
      </BaseCard>

      <TabsNav v-model="tab" :tabs="tabs" class="mt-5" />

      <div
        v-if="needsTunnel"
        class="mt-4 card p-3 flex items-start gap-3"
        style="border-color: var(--c-accent)"
      >
        <Info class="w-4 h-4 shrink-0 mt-0.5" style="color: var(--c-accent)" />
        <div class="text-xs leading-relaxed">
          <p class="font-medium" style="color: var(--c-text)">Ни один узел ещё не публикует</p>
          <p class="text-dim mt-0.5">
            Токен сохранён, аккаунт определён. Домен стека публикует та машина, где стек работает —
            перейдите на вкладку «Туннели» и закрепите туннель хотя бы за одним узлом.
          </p>
        </div>
      </div>

      <!-- Маршруты -->
      <div v-if="tab === 'routes'" class="mt-4">
        <div class="flex justify-end mb-3">
          <BaseButton variant="primary" size="sm" @click="openCreateRoute">
            <Plus class="w-4 h-4" />
            Добавить маршрут
          </BaseButton>
        </div>

        <div v-if="!sortedRoutes.length" class="card">
          <EmptyState
            title="Маршрутов нет"
            text="Маршрут связывает публичный домен с сервисом стека через туннель его узла."
            :icon="Cloud"
          >
            <BaseButton variant="primary" size="sm" @click="openCreateRoute">
              <Plus class="w-4 h-4" />
              Добавить маршрут
            </BaseButton>
          </EmptyState>
        </div>

        <div v-else class="card overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-dim border-b" style="border-color: var(--c-border)">
                <th class="font-medium px-3 py-2">Hostname</th>
                <th class="font-medium px-3 py-2">Зона</th>
                <th class="font-medium px-3 py-2">Стек</th>
                <th class="font-medium px-3 py-2">Сервис</th>
                <th class="font-medium px-3 py-2">Target</th>
                <th class="font-medium px-3 py-2">DNS</th>
                <th class="font-medium px-3 py-2">Создан</th>
                <th class="font-medium px-3 py-2"></th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="r in sortedRoutes"
                :key="r.id"
                class="border-b last:border-0"
                style="border-color: var(--c-border)"
              >
                <td class="px-3 py-2">
                  <a
                    :href="`https://${r.hostname}${r.path}`"
                    target="_blank"
                    rel="noopener"
                    class="inline-flex items-center gap-1 font-medium hover:underline"
                  >
                    {{ r.hostname }}
                    <ExternalLink class="w-3 h-3 text-faint" />
                  </a>
                  <p v-if="r.path" class="font-mono text-[11px] text-faint">{{ r.path }}</p>
                </td>
                <td class="px-3 py-2 text-dim">{{ r.zone_name || '—' }}</td>
                <td class="px-3 py-2">
                  <RouterLink :to="`/stacks/${r.stack_id}`" class="hover:underline">
                    {{ r.stack_name || `#${r.stack_id}` }}
                  </RouterLink>
                </td>
                <td class="px-3 py-2 whitespace-nowrap">
                  <span class="font-mono text-xs">{{ r.service }}:{{ r.port }}</span>
                  <span class="text-[11px] text-faint ml-1">{{ r.scheme }}</span>
                </td>
                <td class="px-3 py-2 font-mono text-xs text-dim truncate max-w-[16rem]">
                  {{ r.target }}
                </td>
                <td class="px-3 py-2">
                  <span
                    v-if="r.dns_ok"
                    class="inline-flex items-center gap-1 text-xs"
                    style="color: #22c55e"
                    title="DNS-запись на месте"
                  >
                    <CheckCircle2 class="w-3.5 h-3.5" />
                    ок
                  </span>
                  <span
                    v-else
                    class="inline-flex items-center gap-1 text-xs"
                    style="color: #eab308"
                    title="DNS не настроен"
                  >
                    <AlertTriangle class="w-3.5 h-3.5" />
                    DNS не настроен
                  </span>
                </td>
                <td class="px-3 py-2 text-xs text-dim whitespace-nowrap">
                  {{ formatDate(r.created_at) }}
                </td>
                <td class="px-3 py-2">
                  <div class="flex items-center justify-end gap-1.5">
                    <BaseButton size="xs" @click="openEditRoute(r)">
                      <Pencil class="w-3.5 h-3.5" />
                    </BaseButton>
                    <BaseButton size="xs" variant="danger" @click="removeRoute(r)">
                      <Trash2 class="w-3.5 h-3.5" />
                    </BaseButton>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <!-- Туннели по узлам -->
      <div v-else-if="tab === 'tunnels'" class="mt-4 space-y-3">
        <p class="text-xs text-dim">
          Домен стека публикует та машина, где стек работает: у каждого узла свой туннель.
        </p>

        <div v-if="!nodes.length" class="card">
          <EmptyState
            title="Узлов нет"
            text="Список узлов пуст — добавьте сервер в разделе «Узлы»."
            :icon="Server"
          >
            <RouterLink to="/nodes">
              <BaseButton size="sm">К узлам</BaseButton>
            </RouterLink>
          </EmptyState>
        </div>

        <BaseCard v-for="n in nodes" :key="n.node_id" :padded="false">
          <template #header>
            <div class="flex items-center gap-2 flex-wrap">
              <Server class="w-4 h-4 text-dim" />
              <h2 class="text-sm font-semibold truncate">{{ n.node_name }}</h2>
              <span
                v-if="n.local"
                class="text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: var(--c-accent-soft); color: var(--c-accent)"
              >
                этот сервер
              </span>
              <StatusBadge v-if="n.tunnel_id" :status="n.status" size="xs" />
              <span v-else class="text-[11px] text-faint">туннель не закреплён</span>
            </div>
          </template>

          <template #actions>
            <template v-if="n.tunnel_id">
              <BaseButton size="xs" @click="openNodeConfig(n)">
                <FileCode2 class="w-3.5 h-3.5" />
                Конфигурация
              </BaseButton>
              <BaseButton
                size="xs"
                variant="danger"
                :loading="busy === `detach-${n.node_id}`"
                @click="detachNode(n)"
              >
                <Link2Off class="w-3.5 h-3.5" />
                Открепить
              </BaseButton>
            </template>
            <template v-else>
              <BaseButton size="xs" @click="openSelectTunnel(n)">Выбрать существующий</BaseButton>
              <BaseButton variant="primary" size="xs" @click="openCreateTunnel(n)">
                <Plus class="w-3.5 h-3.5" />
                Создать туннель
              </BaseButton>
            </template>
          </template>

          <div class="p-4 space-y-3">
            <div
              v-if="!n.tunnel_id"
              class="rounded-lg border p-3 flex items-start gap-3"
              style="border-color: rgba(234, 179, 8, 0.4); background-color: rgba(234, 179, 8, 0.08)"
            >
              <AlertTriangle class="w-4 h-4 shrink-0 mt-0.5" style="color: #eab308" />
              <div class="text-xs leading-relaxed">
                <p class="font-medium" style="color: var(--c-text)">Узел ничего не публикует</p>
                <p class="text-dim mt-0.5">
                  Создайте для него туннель или закрепите существующий — только после этого домены
                  стеков этого узла станут доступны снаружи.
                </p>
              </div>
            </div>

            <div v-else>
              <p class="text-[11px] text-faint">Туннель</p>
              <p class="text-sm font-medium truncate">{{ n.tunnel_name || '—' }}</p>
              <p class="font-mono text-[11px] text-faint truncate" :title="n.tunnel_id">
                {{ n.tunnel_id }}
              </p>
            </div>

            <div class="grid grid-cols-2 sm:grid-cols-4 gap-3">
              <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
                <p class="text-[11px] text-faint">Соединения</p>
                <p class="text-sm font-medium mt-1">{{ n.connections }}</p>
              </div>
              <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
                <p class="text-[11px] text-faint">Маршруты узла</p>
                <p class="text-sm font-medium mt-1">{{ n.routes }}</p>
              </div>
              <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
                <p class="text-[11px] text-faint">cloudflared</p>
                <div class="mt-1">
                  <StatusBadge :status="n.cloudflared_running ? 'running' : 'stopped'" size="xs" />
                </div>
              </div>
              <div class="rounded-lg p-3" style="background-color: var(--c-surface-2)">
                <p class="text-[11px] text-faint">Стеки узла</p>
                <p class="text-sm font-medium mt-1">{{ clusterNode(n.node_id)?.stacks ?? 0 }}</p>
              </div>
            </div>

            <p v-if="n.error" class="text-xs break-all" style="color: #f87171">{{ n.error }}</p>
          </div>
        </BaseCard>
      </div>

      <!-- Конфигурация -->
      <BaseCard
        v-else-if="tab === 'config'"
        class="mt-4"
        title="config.yml"
        subtitle="Сгенерированная конфигурация cloudflared выбранного узла"
      >
        <template #actions>
          <select v-model.number="configNodeId" class="field w-auto text-xs">
            <option v-for="n in nodes" :key="n.node_id" :value="n.node_id">
              {{ n.node_name }}{{ n.tunnel_id ? '' : ' — без туннеля' }}
            </option>
          </select>
          <BaseButton size="sm" :loading="configLoading" @click="loadConfig">
            <RefreshCw class="w-4 h-4" />
            Обновить
          </BaseButton>
        </template>
        <LoadingBlock v-if="configLoading && !configText" />
        <EmptyState
          v-else-if="!configText"
          title="Конфигурации нет"
          text="У выбранного узла ещё нет туннеля или маршрутов."
          :icon="FileCode2"
        />
        <YamlEditor v-else :model-value="configText" :readonly="true" height="26rem" />
      </BaseCard>

      <!-- Логи -->
      <div v-else-if="tab === 'logs'" class="mt-4">
        <LogViewer
          :lines="logLines"
          live
          height="30rem"
          title="cloudflared"
          @clear="logLines = []"
        />
      </div>

      <RouteFormModal v-model="routeModal" :route="editRoute" @saved="onRouteSaved" />

      <!-- Новый туннель для узла -->
      <BaseModal v-model="createModal" title="Новый туннель" width="30rem">
        <div class="space-y-3">
          <p class="text-xs text-dim">
            Туннель будет создан в Cloudflare и сразу закреплён за узлом
            <span class="font-medium" style="color: var(--c-text)">«{{ createFor?.node_name }}».</span>
          </p>
          <div>
            <label class="label">Имя туннеля</label>
            <input
              v-model="newTunnel"
              class="field font-mono text-xs"
              autocomplete="off"
              placeholder="dockster-node"
              @keyup.enter="createTunnel"
            />
          </div>
        </div>
        <template #footer>
          <BaseButton size="sm" @click="createModal = false">Отмена</BaseButton>
          <BaseButton
            size="sm"
            variant="primary"
            :loading="busy === 'tunnel-create'"
            @click="createTunnel"
          >
            Создать
          </BaseButton>
        </template>
      </BaseModal>

      <!-- Выбор существующего туннеля -->
      <BaseModal v-model="selectModal" title="Выбор туннеля" width="40rem">
        <p class="text-xs text-dim mb-3">
          Туннель будет закреплён за узлом
          <span class="font-medium" style="color: var(--c-text)">«{{ selectFor?.node_name }}».</span>
        </p>

        <EmptyState
          v-if="!cf.tunnels.length"
          title="Туннелей нет"
          text="В аккаунте Cloudflare пока нет туннелей — создайте новый."
          :icon="Cloud"
        />

        <div v-else class="space-y-2 max-h-[50vh] overflow-y-auto">
          <div
            v-for="t in cf.tunnels"
            :key="t.id"
            class="rounded-lg border px-3 py-2 flex flex-wrap items-center gap-x-3 gap-y-2"
            style="border-color: var(--c-border); background-color: var(--c-surface-2)"
          >
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2 flex-wrap">
                <span class="text-sm font-medium truncate">{{ t.name }}</span>
                <StatusBadge :status="t.status" size="xs" />
              </div>
              <p class="font-mono text-[11px] text-faint truncate mt-0.5" :title="t.id">
                {{ t.id }}
              </p>
            </div>
            <div class="text-[11px] text-dim shrink-0">
              {{ t.connections }} соединений · {{ formatDate(t.created_at) }}
            </div>
            <div class="flex items-center gap-1.5 shrink-0">
              <BaseButton
                size="xs"
                variant="primary"
                :loading="busy === `select-${t.id}`"
                @click="selectTunnel(t.id, t.name)"
              >
                Закрепить
              </BaseButton>
              <BaseButton
                size="xs"
                variant="danger"
                :loading="busy === `remove-${t.id}`"
                title="Удалить туннель в Cloudflare"
                @click="removeTunnel(t.id, t.name)"
              >
                <Trash2 class="w-3.5 h-3.5" />
              </BaseButton>
            </div>
          </div>
        </div>

        <template #footer>
          <BaseButton size="sm" @click="selectModal = false">Закрыть</BaseButton>
        </template>
      </BaseModal>
    </template>

    <BaseModal v-model="applyModal" title="Результат применения" width="46rem">
      <pre
        class="font-mono text-xs whitespace-pre-wrap break-all max-h-[60vh] overflow-auto rounded-lg p-3"
        style="background-color: #0a0c10; color: #cdd3de"
        >{{ applyLog }}</pre
      >
      <template #footer>
        <BaseButton size="sm" @click="applyModal = false">Закрыть</BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
