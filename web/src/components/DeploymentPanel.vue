<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import LogViewer from './ui/LogViewer.vue'
import StatusBadge from './ui/StatusBadge.vue'
import { api, errorMessage } from '@/api'
import { openSse, type SseConnection } from '@/api/sse'
import type { DeploymentStatus } from '@/api/types'
import { formatDuration } from '@/utils/format'

const props = defineProps<{ deploymentId: number | null }>()
const emit = defineEmits<{ close: []; finished: [DeploymentStatus] }>()

const lines = ref<string[]>([])
const status = ref<DeploymentStatus>('running')
const kind = ref('')
const stackName = ref('')
const durationMs = ref(0)
const errorText = ref('')
const startedAt = ref<number>(0)
const elapsed = ref(0)

let conn: SseConnection | null = null
let ticker: number | null = null

function stop(): void {
  conn?.close()
  conn = null
  if (ticker !== null) {
    clearInterval(ticker)
    ticker = null
  }
}

function pushChunk(text: string): void {
  for (const l of text.split('\n')) {
    if (l !== '' || lines.value.length) lines.value.push(l)
  }
}

async function start(id: number): Promise<void> {
  stop()
  lines.value = []
  errorText.value = ''
  status.value = 'running'
  startedAt.value = Date.now()
  elapsed.value = 0
  ticker = window.setInterval(() => {
    if (status.value === 'running') elapsed.value = Date.now() - startedAt.value
  }, 500)

  // Подтягиваем уже накопленный лог, чтобы не потерять начало операции
  try {
    const d = await api.deployments.get(id)
    kind.value = d.kind
    stackName.value = d.stack_name
    status.value = d.status
    durationMs.value = d.duration_ms
    errorText.value = d.error ?? ''
    if (d.log) pushChunk(d.log.replace(/\n$/, ''))
    if (d.started_at) startedAt.value = new Date(d.started_at).getTime()
    if (d.status !== 'running') {
      stop()
      return
    }
  } catch (e) {
    lines.value.push(`! не удалось получить деплой: ${errorMessage(e)}`)
  }

  conn = openSse(api.deployments.streamPath(id), {
    on: {
      log: (data) => {
        const line = (data as { line?: string })?.line
        if (typeof line === 'string') pushChunk(line.replace(/\n$/, ''))
      },
      done: (data) => {
        const s = (data as { status?: DeploymentStatus })?.status ?? 'success'
        status.value = s
        durationMs.value = Date.now() - startedAt.value
        stop()
        emit('finished', s)
      },
      error: (data) => {
        const msg =
          typeof data === 'string' ? data : ((data as { error?: string })?.error ?? 'ошибка потока')
        errorText.value = msg
      },
    },
  })
}

watch(
  () => props.deploymentId,
  (id) => {
    if (id) void start(id)
    else stop()
  },
  { immediate: true },
)

onBeforeUnmount(stop)
</script>

<template>
  <Teleport to="body">
    <div
      v-if="deploymentId"
      class="fixed inset-0 z-40 flex justify-end"
      style="background: rgba(0, 0, 0, 0.45)"
      @mousedown.self="emit('close')"
    >
      <aside
        class="w-full max-w-3xl h-full flex flex-col border-l anim-in"
        style="background-color: var(--c-surface); border-color: var(--c-border)"
      >
        <header
          class="flex items-center justify-between gap-3 px-4 py-3 border-b shrink-0"
          style="border-color: var(--c-border)"
        >
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <h3 class="text-sm font-semibold truncate">
                Деплой #{{ deploymentId }}
                <span v-if="kind" class="font-mono text-xs text-dim">· {{ kind }}</span>
              </h3>
              <StatusBadge :status="status" />
            </div>
            <p class="text-xs text-dim mt-0.5 truncate">
              <span v-if="stackName">{{ stackName }} · </span>
              {{
                status === 'running'
                  ? formatDuration(elapsed)
                  : formatDuration(durationMs || elapsed)
              }}
            </p>
          </div>
          <button class="p-1 rounded-md text-dim hover:opacity-70" @click="emit('close')">
            <X class="w-4 h-4" />
          </button>
        </header>

        <div
          v-if="errorText"
          class="mx-4 mt-3 text-xs px-3 py-2 rounded-lg"
          style="background: rgba(239, 68, 68, 0.12); color: #f87171"
        >
          {{ errorText }}
        </div>

        <div class="flex-1 min-h-0 p-4">
          <LogViewer
            :lines="lines"
            live
            height="100%"
            title="Вывод команды"
            @clear="lines = []"
          />
        </div>
      </aside>
    </div>
  </Teleport>
</template>
