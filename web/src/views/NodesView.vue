<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  ArrowUpCircle,
  ChevronDown,
  ChevronRight,
  Cloud,
  Crown,
  KeyRound,
  Lock,
  Network,
  Pencil,
  Plus,
  RefreshCw,
  Server,
  Trash2,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import BootstrapScript from '@/components/nodes/BootstrapScript.vue'
import HandoverModal from '@/components/nodes/HandoverModal.vue'
import NodeFormModal from '@/components/nodes/NodeFormModal.vue'
import { api, errorMessage } from '@/api'
import type { ClusterNode, VersionInfo } from '@/api/types'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { usePolling } from '@/composables/usePolling'
import { formatRelative } from '@/utils/format'

const toasts = useToastStore()
const confirm = useConfirmStore()

const items = ref<ClusterNode[]>([])
const loading = ref(true)
const probing = ref(0)
const removing = ref(0)
const applying = ref(false)
const updating = ref(0)
const applyingSsh = ref(0)
const version = ref<VersionInfo | null>(null)

// Лог последней операции над кластером — раскрывающийся блок под шапкой
const opLog = ref('')
const opTitle = ref('')
const opOpen = ref(false)

// Подсказка по подключению узла: скрипт тянем только когда её раскрыли
const hintOpen = ref(false)

const formOpen = ref(false)
const editing = ref<ClusterNode | null>(null)

const handoverOpen = ref(false)
const handoverNode = ref<ClusterNode | null>(null)

const onlineCount = computed(() => items.value.filter((n) => n.status === 'online').length)

const subtitle = computed(() => {
  const base = `${items.value.length} узлов · ${onlineCount.value} на связи`
  // Последняя версия известна не всегда: образ может быть закрыт, и это не ошибка.
  return version.value?.latest ? `${base} · последняя версия ${version.value.latest}` : base
})

async function load(): Promise<void> {
  items.value = (await api.nodes.list()) ?? []
}

async function loadVersion(): Promise<void> {
  try {
    version.value = await api.system.version()
  } catch {
    version.value = null
  }
}

function showLog(title: string, log: string): void {
  opTitle.value = title
  opLog.value = log || 'Лог пуст'
  opOpen.value = true
}

async function reload(): Promise<void> {
  try {
    await load()
  } catch (e) {
    toasts.error('Не удалось загрузить узлы', errorMessage(e))
  }
}

function openCreate(): void {
  editing.value = null
  formOpen.value = true
}

function openEdit(n: ClusterNode): void {
  editing.value = n
  formOpen.value = true
}

function openHandover(n: ClusterNode): void {
  handoverNode.value = n
  handoverOpen.value = true
}

function sshLabel(n: ClusterNode): string {
  if (!n.has_ssh) return '—'
  const user = n.ssh_user || 'root'
  const host = n.ssh_host || '?'
  const port = n.ssh_port && n.ssh_port !== 22 ? `:${n.ssh_port}` : ''
  return `${user}@${host}${port}`
}

async function probe(n: ClusterNode): Promise<void> {
  probing.value = n.id
  try {
    const fresh = await api.nodes.probe(n.id)
    const i = items.value.findIndex((x) => x.id === n.id)
    if (i >= 0) items.value[i] = fresh
    if (fresh.status === 'online') toasts.success('Узел на связи', fresh.name)
    else toasts.warning('Узел не отвечает', fresh.last_error || fresh.name)
  } catch (e) {
    toasts.error('Не удалось проверить узел', errorMessage(e))
  } finally {
    probing.value = 0
  }
}

async function remove(n: ClusterNode): Promise<void> {
  const res = await confirm.ask({
    title: 'Удалить узел?',
    text: `Узел «${n.name}» будет отключён от кластера. Контейнеры на нём останутся, но управлять ими из Dockster станет нельзя.`,
    confirmLabel: 'Удалить',
    danger: true,
    requireText: n.name,
  })
  if (!res.ok) return
  removing.value = n.id
  try {
    await api.nodes.remove(n.id)
    toasts.success('Узел удалён', n.name)
    await load()
  } catch (e) {
    toasts.error('Не удалось удалить узел', errorMessage(e))
  } finally {
    removing.value = 0
  }
}

async function applyMesh(): Promise<void> {
  applying.value = true
  try {
    const res = await api.nodes.applyMesh()
    showLog('Лог применения приватной сети', res.log)
    if (res.ok) toasts.success('Приватная сеть применена')
    else toasts.error('Применение завершилось с ошибкой', 'Смотрите лог')
    await load()
  } catch (e) {
    toasts.error('Не удалось применить приватную сеть', errorMessage(e))
  } finally {
    applying.value = false
  }
}

/** Обновление узла: pull нового образа и пересоздание его контейнера на нём. */
async function update(n: ClusterNode): Promise<void> {
  const text = n.local
    ? 'Панель скачает свежий образ и пересоздаст собственный контейнер. На полминуты она перестанет отвечать — страницу нужно будет обновить. Стеки при этом продолжат работать.'
    : `Узел «${n.name}» скачает свежий образ и пересоздаст контейнер агента. Стеки на нём продолжат работать, но пару минут узел будет не на связи.`
  const res = await confirm.ask({
    title: n.local ? 'Обновить мастер?' : 'Обновить узел?',
    text,
    confirmLabel: 'Обновить',
  })
  if (!res.ok) return

  updating.value = n.id
  try {
    const out = await api.nodes.updateVersion(n.id)
    showLog(`Обновление узла «${n.name}»`, (out.log ?? []).join('\n'))
    if (out.started) toasts.success('Узел обновляется', out.message)
    else toasts.info('Обновление не потребовалось', out.message)
    await load()
  } catch (e) {
    const msg = errorMessage(e)
    toasts.error('Не удалось обновить узел', msg)
    // Обычно причина одна: Dockster запущен не в контейнере и пересоздать себя не может.
    showLog(
      `Обновление узла «${n.name}»`,
      `${msg}\n\nОбновить вручную:\n  docker pull ghcr.io/asyncdargen/dockster:latest\n  docker compose up -d   # либо docker rm -f <контейнер> и запуск заново`,
    )
  } finally {
    updating.value = 0
  }
}

/** Применяет политику SSH-доступа на машине узла прямо сейчас. */
async function applySsh(n: ClusterNode): Promise<void> {
  applyingSsh.value = n.id
  try {
    const res = await api.nodes.applySshAccess(n.id)
    showLog(`SSH-доступ на узле «${n.name}»`, (res.log ?? []).join('\n') + (res.error ? `\n${res.error}` : ''))
    if (res.error) toasts.error('SSH-доступ не применён', res.error)
    else if (res.managed) toasts.success('SSH-доступ применён', 'Вход по паролю выключен')
    else toasts.success('Управление снято', 'Вход по паролю снова разрешён')
    await load()
  } catch (e) {
    toasts.error('Не удалось применить SSH-доступ', errorMessage(e))
  } finally {
    applyingSsh.value = 0
  }
}

onMounted(async () => {
  await reload()
  void loadVersion()
  loading.value = false
})

usePolling(load, 10000, false)
</script>

<template>
  <div>
    <PageHeader title="Узлы" :subtitle="subtitle">
      <template #actions>
        <BaseButton size="sm" :loading="applying" @click="applyMesh">
          <Network class="w-4 h-4" />
          Применить приватную сеть
        </BaseButton>
        <BaseButton variant="primary" size="sm" @click="openCreate">
          <Plus class="w-4 h-4" />
          Добавить узел
        </BaseButton>
      </template>
    </PageHeader>

    <!-- Результат последней операции над кластером -->
    <div v-if="opLog" class="card mb-4">
      <button
        class="w-full flex items-center gap-2 px-4 py-3 text-sm font-medium"
        @click="opOpen = !opOpen"
      >
        <component :is="opOpen ? ChevronDown : ChevronRight" class="w-4 h-4 text-dim" />
        {{ opTitle }}
      </button>
      <div v-if="opOpen" class="px-4 pb-4">
        <pre
          class="font-mono text-xs whitespace-pre-wrap break-all max-h-[24rem] overflow-auto rounded-lg p-3"
          style="background-color: #0a0c10; color: #cdd3de"
          >{{ opLog }}</pre
        >
      </div>
    </div>

    <LoadingBlock v-if="loading" />

    <div v-else-if="!items.length" class="card">
      <EmptyState
        title="Узлов нет"
        text="Добавьте сервер с запущенным агентом Dockster, чтобы разносить стеки по разным машинам."
        :icon="Server"
      >
        <BaseButton variant="primary" size="sm" @click="openCreate">
          <Plus class="w-4 h-4" />
          Добавить узел
        </BaseButton>
      </EmptyState>
    </div>

    <div v-else class="space-y-2">
      <div v-for="n in items" :key="n.id" class="card px-4 py-3">
        <div class="flex flex-wrap items-start gap-x-4 gap-y-2">
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2 flex-wrap">
              <span class="text-sm font-medium truncate">{{ n.name }}</span>
              <StatusBadge :status="n.status" size="xs" />
              <span
                v-if="n.role === 'master'"
                class="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded font-medium"
                style="background-color: var(--c-accent-soft); color: var(--c-accent)"
              >
                <Crown class="w-3 h-3" />
                мастер
              </span>
              <span
                v-else
                class="text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
              >
                агент
              </span>
              <span v-if="n.local" class="text-[10px] text-faint">этот сервер</span>
              <span
                v-if="n.cf_tunnel_id"
                class="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
                :title="n.cf_tunnel_id"
              >
                <Cloud class="w-3 h-3" />
                {{ n.cf_tunnel_name || 'туннель' }}
              </span>
              <span
                v-if="n.has_ssh"
                class="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
                title="SSH-доступ сохранён"
              >
                <KeyRound class="w-3 h-3" />
                SSH
              </span>
              <span
                v-if="n.manage_ssh"
                class="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: rgba(16, 185, 129, 0.15); color: #10b981"
                title="Вход только по ключам из настроек, пароль выключен"
              >
                <Lock class="w-3 h-3" />
                доступ управляется
              </span>
              <span
                v-if="n.outdated"
                class="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: rgba(245, 158, 11, 0.15); color: #f59e0b"
                :title="`доступна версия ${n.latest_version}`"
              >
                <ArrowUpCircle class="w-3 h-3" />
                устарел
              </span>
            </div>
            <p class="font-mono text-[11px] text-faint truncate mt-0.5">
              {{ n.endpoint || 'локальный docker.sock' }}
            </p>
            <p v-if="n.description" class="text-xs text-dim mt-0.5">{{ n.description }}</p>
          </div>

          <div class="flex items-center gap-1.5 shrink-0">
            <BaseButton size="xs" :loading="probing === n.id" @click="probe(n)">
              <RefreshCw v-if="probing !== n.id" class="w-3.5 h-3.5" />
              Проверить
            </BaseButton>
            <BaseButton
              size="xs"
              :variant="n.outdated ? 'primary' : 'default'"
              :loading="updating === n.id"
              :title="
                n.outdated
                  ? `Обновить до версии ${n.latest_version}`
                  : 'Скачать свежий образ и пересоздать контейнер'
              "
              @click="update(n)"
            >
              <ArrowUpCircle v-if="updating !== n.id" class="w-3.5 h-3.5" />
              Обновить
            </BaseButton>
            <BaseButton
              v-if="n.manage_ssh"
              size="xs"
              :loading="applyingSsh === n.id"
              title="Разложить ключи и выключить вход по паролю"
              @click="applySsh(n)"
            >
              <Lock v-if="applyingSsh !== n.id" class="w-3.5 h-3.5" />
              SSH-доступ
            </BaseButton>
            <BaseButton v-if="!n.local" size="xs" title="Сделать мастером" @click="openHandover(n)">
              <Crown class="w-3.5 h-3.5" />
              Сделать мастером
            </BaseButton>
            <BaseButton v-if="!n.local" size="xs" title="Изменить" @click="openEdit(n)">
              <Pencil class="w-3.5 h-3.5" />
            </BaseButton>
            <BaseButton
              v-if="!n.local"
              size="xs"
              variant="danger"
              :loading="removing === n.id"
              title="Удалить узел"
              @click="remove(n)"
            >
              <Trash2 class="w-3.5 h-3.5" />
            </BaseButton>
          </div>
        </div>

        <dl
          class="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-x-4 gap-y-2 mt-3 pt-3 border-t"
          style="border-color: var(--c-border)"
        >
          <div>
            <dt class="text-[11px] text-faint">Dockster</dt>
            <dd class="font-mono text-xs">
              {{ n.version || '—' }}
              <span v-if="n.outdated" style="color: #f59e0b">→ {{ n.latest_version }}</span>
            </dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">Docker</dt>
            <dd class="font-mono text-xs">{{ n.docker_version || '—' }}</dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">Стеки</dt>
            <dd class="font-mono text-xs">{{ n.stacks }}</dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">Приватный адрес</dt>
            <dd class="font-mono text-xs">{{ n.wg_address || '—' }}</dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">Docker-подсеть</dt>
            <dd class="font-mono text-xs">{{ n.docker_subnet || '—' }}</dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">SSH</dt>
            <dd class="font-mono text-xs truncate" :title="sshLabel(n)">{{ sshLabel(n) }}</dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">Туннель</dt>
            <dd class="font-mono text-xs truncate">{{ n.cf_tunnel_name || '—' }}</dd>
          </div>
          <div>
            <dt class="text-[11px] text-faint">Был на связи</dt>
            <dd class="text-xs text-dim">{{ formatRelative(n.last_seen) }}</dd>
          </div>
        </dl>

        <p v-if="n.last_error" class="text-xs mt-2" style="color: #f87171">{{ n.last_error }}</p>
      </div>
    </div>

    <!-- Подсказка по подключению -->
    <BaseCard class="mt-4" title="Как подключить узел" :padded="false">
      <template #actions>
        <BaseButton size="sm" @click="hintOpen = !hintOpen">
          <component :is="hintOpen ? ChevronDown : ChevronRight" class="w-4 h-4" />
          {{ hintOpen ? 'Свернуть' : 'Показать' }}
        </BaseButton>
      </template>
      <div v-if="hintOpen" class="p-4 space-y-3">
        <p class="text-xs text-dim">
          Проще всего добавить машину по SSH — Dockster сам зайдёт на неё и всё поставит. Если доступа
          по SSH нет, выполните скрипт на машине вручную, а затем добавьте узел, указав напечатанные
          им адрес и токен.
        </p>
        <BootstrapScript />
      </div>
    </BaseCard>

    <NodeFormModal v-model="formOpen" :editing="editing" @saved="reload" />

    <HandoverModal v-model="handoverOpen" :node="handoverNode" @done="reload" />
  </div>
</template>
