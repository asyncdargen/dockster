<script setup lang="ts">
import { ref } from 'vue'
import { Boxes, Play, RotateCw, ScrollText, Square, Trash2 } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import LogViewer from '@/components/ui/LogViewer.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { api, errorMessage } from '@/api'
import type { SseConnection } from '@/api/sse'
import type { Container, ContainerAction } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { useSse } from '@/composables/useSse'
import { useConfirmStore } from '@/stores/confirm'
import { useToastStore } from '@/stores/toasts'
import { truncate } from '@/utils/format'

const props = defineProps<{ stackId: number }>()

const toasts = useToastStore()
const confirm = useConfirmStore()
const sse = useSse()

const items = ref<Container[]>([])
const loading = ref(true)
const busyId = ref<string | null>(null)

async function load(): Promise<void> {
  try {
    items.value = (await api.stacks.containers(props.stackId)) ?? []
  } catch (e) {
    if (loading.value) toasts.error('Не удалось загрузить контейнеры', errorMessage(e))
  } finally {
    loading.value = false
  }
}

usePolling(load, 5000)

async function run(c: Container, action: ContainerAction): Promise<void> {
  busyId.value = c.id
  try {
    await api.containers.action(c.id, action)
    await load()
  } catch (e) {
    toasts.error(`Не удалось выполнить «${action}»`, errorMessage(e))
  } finally {
    busyId.value = null
  }
}

async function remove(c: Container): Promise<void> {
  const res = await confirm.ask({
    title: 'Удалить контейнер?',
    text: `${c.name} будет удалён. Если он часть стека, compose пересоздаст его при следующем запуске.`,
    danger: true,
    confirmLabel: 'Удалить',
  })
  if (!res.ok) return
  busyId.value = c.id
  try {
    await api.containers.remove(c.id)
    toasts.success('Контейнер удалён', c.name)
    await load()
  } catch (e) {
    toasts.error('Не удалось удалить контейнер', errorMessage(e))
  } finally {
    busyId.value = null
  }
}

// --- Живые логи контейнера ---

const MAX_LINES = 5000

const logsFor = ref<Container | null>(null)
const logsOpen = ref(false)
const lines = ref<string[]>([])
const tail = ref(200)
let conn: SseConnection | null = null

function startStream(): void {
  const c = logsFor.value
  if (!c) return
  conn?.close()
  conn = sse.open(api.containers.logsPath(c.id, tail.value, true), {
    on: {
      log: (data) => {
        const line = (data as { line?: string; stream?: string })?.line
        if (typeof line !== 'string') return
        lines.value.push(line.replace(/\n$/, ''))
        if (lines.value.length > MAX_LINES) {
          lines.value.splice(0, lines.value.length - MAX_LINES)
        }
      },
    },
  })
}

function openLogs(c: Container): void {
  logsFor.value = c
  lines.value = []
  logsOpen.value = true
  startStream()
}

function setTail(n: number): void {
  tail.value = n
  lines.value = []
  startStream()
}

function closeLogs(): void {
  conn = null
  sse.closeAll()
  logsOpen.value = false
  logsFor.value = null
  lines.value = []
}
</script>

<template>
  <BaseCard title="Контейнеры" :subtitle="`${items.length} шт.`" :padded="false">
    <LoadingBlock v-if="loading" />
    <EmptyState
      v-else-if="!items.length"
      title="Контейнеров нет"
      text="Запустите стек действием Up на вкладке «Обзор»."
      :icon="Boxes"
    />
    <div v-else class="overflow-x-auto">
      <table class="w-full text-xs">
        <thead>
          <tr class="text-left text-faint" style="background-color: var(--c-surface-2)">
            <th class="font-medium px-3 py-2">Имя</th>
            <th class="font-medium px-3 py-2">Сервис</th>
            <th class="font-medium px-3 py-2">Образ</th>
            <th class="font-medium px-3 py-2">Состояние</th>
            <th class="font-medium px-3 py-2">Health</th>
            <th class="font-medium px-3 py-2">Порты</th>
            <th class="font-medium px-3 py-2">Сети</th>
            <th class="font-medium px-3 py-2 text-right">Действия</th>
          </tr>
        </thead>
        <tbody class="divide-y" style="border-color: var(--c-border)">
          <tr v-for="c in items" :key="c.id">
            <td class="px-3 py-2 align-top">
              <div class="flex items-center gap-1.5">
                <span class="font-mono">{{ c.name }}</span>
                <span
                  v-if="c.update_available"
                  class="text-[10px] px-1.5 py-0.5 rounded whitespace-nowrap"
                  style="background: rgba(234, 179, 8, 0.14); color: #eab308"
                  title="Доступен более свежий образ"
                >
                  обновление
                </span>
              </div>
            </td>
            <td class="px-3 py-2 align-top">{{ c.service || '—' }}</td>
            <td class="px-3 py-2 align-top font-mono text-dim" :title="c.image">
              {{ truncate(c.image, 34) }}
            </td>
            <td class="px-3 py-2 align-top">
              <StatusBadge :status="c.state" size="xs" />
              <p class="text-faint mt-0.5 whitespace-nowrap">{{ c.status }}</p>
            </td>
            <td class="px-3 py-2 align-top">
              <StatusBadge :status="c.health" size="xs" />
            </td>
            <td class="px-3 py-2 align-top">
              <div class="flex flex-col gap-0.5">
                <span v-for="(p, i) in c.ports ?? []" :key="i" class="font-mono whitespace-nowrap">
                  {{ p.host }}:{{ p.container }}/{{ p.proto }}
                </span>
                <span v-if="!(c.ports ?? []).length" class="text-faint">—</span>
              </div>
            </td>
            <td class="px-3 py-2 align-top text-dim">
              {{ (c.networks ?? []).join(', ') || '—' }}
            </td>
            <td class="px-3 py-2 align-top">
              <div class="flex items-center gap-1 justify-end">
                <BaseButton
                  v-if="c.state !== 'running'"
                  size="xs"
                  :disabled="busyId === c.id"
                  title="Запустить"
                  @click="run(c, 'start')"
                >
                  <Play class="w-3.5 h-3.5" />
                </BaseButton>
                <BaseButton
                  v-else
                  size="xs"
                  :disabled="busyId === c.id"
                  title="Остановить"
                  @click="run(c, 'stop')"
                >
                  <Square class="w-3.5 h-3.5" />
                </BaseButton>
                <BaseButton
                  size="xs"
                  :disabled="busyId === c.id"
                  title="Перезапустить"
                  @click="run(c, 'restart')"
                >
                  <RotateCw class="w-3.5 h-3.5" />
                </BaseButton>
                <BaseButton size="xs" title="Логи" @click="openLogs(c)">
                  <ScrollText class="w-3.5 h-3.5" />
                </BaseButton>
                <BaseButton
                  size="xs"
                  variant="danger"
                  :disabled="busyId === c.id"
                  title="Удалить"
                  @click="remove(c)"
                >
                  <Trash2 class="w-3.5 h-3.5" />
                </BaseButton>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <BaseModal
      :model-value="logsOpen"
      width="64rem"
      :title="`Логи · ${logsFor?.name ?? ''}`"
      @update:model-value="closeLogs"
    >
      <LogViewer
        :lines="lines"
        :tail="tail"
        live
        height="60vh"
        @update:tail="setTail"
        @clear="lines = []"
      />
    </BaseModal>
  </BaseCard>
</template>
