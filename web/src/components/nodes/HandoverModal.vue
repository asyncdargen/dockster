<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowUpRight, Crown, Loader2, TriangleAlert } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import LogViewer from '@/components/ui/LogViewer.vue'
import { api, errorMessage } from '@/api'
import type { ClusterNode, HandoverPayload } from '@/api/types'
import { useSse } from '@/composables/useSse'

const props = defineProps<{ modelValue: boolean; node: ClusterNode | null }>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; done: [] }>()

const sse = useSse()

const masterEndpoint = ref('')
const agentToken = ref('')
const stopStacks = ref(false)
const typed = ref('')

const running = ref(false)
const started = ref(false)
const finished = ref(false)
/** Поток оборвался до события done — при переносе это нормально. */
const lost = ref(false)
const lines = ref<string[]>([])
const targetUrl = ref('')
const errorText = ref('')

const nodeName = computed(() => props.node?.name ?? '')
const canStart = computed(
  () => !running.value && typed.value.trim() === nodeName.value && masterEndpoint.value.trim() !== '',
)
// Пока перенос идёт, случайное закрытие оборвёт единственный источник лога
const closable = computed(() => !running.value)

function selfEndpoint(): string {
  const { protocol, hostname, port } = window.location
  return `${protocol}//${hostname}:${port || 80}`
}

function push(line: string): void {
  for (const l of line.replace(/\n$/, '').split('\n')) lines.value.push(l)
}

function attach(): void {
  sse.open(api.cluster.handoverStreamPath(), {
    // Переподключаться некуда: мастер на этой машине уходит в перезапуск
    maxRetries: 0,
    on: {
      log: (data) => {
        const l = (data as { line?: string })?.line
        if (typeof l === 'string') push(l)
      },
      done: (data) => {
        const d = (data as { error?: string; target_url?: string }) ?? {}
        if (d.target_url) targetUrl.value = d.target_url
        if (d.error) errorText.value = d.error
        finished.value = true
        running.value = false
        emit('done')
      },
    },
    onError: () => {
      if (finished.value) return
      // Мастер уже гасится, обновлять список узлов отсюда бессмысленно
      lost.value = true
      running.value = false
    },
  })
}

async function start(): Promise<void> {
  if (!props.node) return
  const payload: HandoverPayload = {
    target_node_id: props.node.id,
    master_endpoint: masterEndpoint.value.trim(),
    stop_stacks: stopStacks.value,
  }
  const t = agentToken.value.trim()
  if (t) payload.agent_token = t

  running.value = true
  started.value = true
  errorText.value = ''
  lines.value = []
  try {
    // Лог берём только из потока: он отдаёт всё с начала операции, и строки,
    // взятые заодно из ответа, задвоились бы.
    const st = await api.cluster.handover(payload)
    if (st.target_url) targetUrl.value = st.target_url
    if (st.error) errorText.value = st.error
  } catch (e) {
    errorText.value = errorMessage(e)
    running.value = false
    started.value = false
    return
  }
  attach()
}

function close(): void {
  emit('update:modelValue', false)
}

async function pickUpRunning(): Promise<void> {
  // Перенос мог быть запущен до открытия модалки — подхватываем его лог
  try {
    const st = await api.cluster.handoverState()
    if (!st.running) return
    started.value = true
    running.value = true
    lines.value = []
    targetUrl.value = st.target_url ?? ''
    attach()
  } catch {
    // нет состояния — значит переносов не было
  }
}

watch(
  () => props.modelValue,
  (v) => {
    if (!v) {
      sse.closeAll()
      return
    }
    masterEndpoint.value = selfEndpoint()
    agentToken.value = ''
    stopStacks.value = false
    typed.value = ''
    running.value = false
    started.value = false
    finished.value = false
    lost.value = false
    lines.value = []
    targetUrl.value = ''
    errorText.value = ''
    void pickUpRunning()
  },
)
</script>

<template>
  <BaseModal
    :model-value="modelValue"
    title="Сделать мастером"
    width="40rem"
    :closable="closable"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div v-if="!started" class="space-y-4">
      <div
        class="flex gap-2.5 rounded-lg p-3"
        style="background: rgba(234, 179, 8, 0.1); border: 1px solid rgba(234, 179, 8, 0.25)"
      >
        <TriangleAlert class="w-4 h-4 shrink-0 mt-0.5" style="color: #eab308" />
        <div class="text-xs space-y-1">
          <p>
            Панель переедет на узел «<span class="font-medium">{{ nodeName }}</span
            >». Эта машина станет обычным агентом и перезапустится, поэтому текущая вкладка перестанет
            отвечать.
          </p>
          <p class="text-dim">
            База, настройки и стеки уезжают на новый мастер. В конце появится ссылка на его адрес.
          </p>
        </div>
      </div>

      <div>
        <label class="label">Адрес этой машины для нового мастера</label>
        <input v-model="masterEndpoint" class="field font-mono" placeholder="http://1.2.3.4:8080" />
        <p class="text-[11px] text-faint mt-1">
          по нему новый мастер будет обращаться к этой машине как к агенту — адрес должен быть виден
          с той стороны
        </p>
      </div>

      <div>
        <label class="label">Токен агента</label>
        <input v-model="agentToken" class="field font-mono" type="password" autocomplete="off" />
        <p class="text-[11px] text-faint mt-1">пусто — сгенерируется автоматически</p>
      </div>

      <label class="flex items-center gap-2 text-sm cursor-pointer">
        <input v-model="stopStacks" type="checkbox" class="accent-indigo-500" />
        Погасить стеки этой машины перед переносом
      </label>

      <div>
        <label class="label">
          Введите название узла <span class="font-mono">{{ nodeName }}</span
          >, чтобы подтвердить
        </label>
        <input v-model="typed" class="field font-mono" autocomplete="off" :placeholder="nodeName" />
      </div>

      <p v-if="errorText" class="text-xs" style="color: #f87171">{{ errorText }}</p>
    </div>

    <div v-else class="space-y-3">
      <div v-if="running" class="flex items-center gap-2 text-sm">
        <Loader2 class="w-4 h-4 animate-spin" style="color: var(--c-accent)" />
        Переносим роль мастера на «{{ nodeName }}»
      </div>

      <div
        v-else-if="lost"
        class="flex gap-2.5 rounded-lg p-3"
        style="background: var(--c-accent-soft)"
      >
        <Crown class="w-4 h-4 shrink-0 mt-0.5" style="color: var(--c-accent)" />
        <div class="text-xs space-y-1">
          <p>Связь с этой панелью оборвалась — так и должно быть: мастер уже перезапускается агентом.</p>
          <p class="text-dim">Дальнейший ход переноса виден на новой панели.</p>
        </div>
      </div>

      <p v-else-if="errorText" class="text-xs" style="color: #f87171">{{ errorText }}</p>

      <p v-else class="text-sm">Перенос завершён.</p>

      <template v-if="targetUrl && !running">
        <a
          :href="targetUrl"
          class="w-full inline-flex items-center justify-center gap-2 rounded-lg px-4 py-3 text-sm font-medium text-white"
          style="background-color: var(--c-accent)"
        >
          <ArrowUpRight class="w-4 h-4" />
          Перейти на новую панель
        </a>
        <p class="text-[11px] text-faint text-center font-mono break-all">{{ targetUrl }}</p>
      </template>

      <LogViewer :lines="lines" live height="20rem" title="Лог переноса" @clear="lines = []" />
    </div>

    <template #footer>
      <template v-if="!started">
        <BaseButton size="sm" @click="close">Отмена</BaseButton>
        <BaseButton size="sm" variant="danger" :disabled="!canStart" @click="start">
          <Crown class="w-3.5 h-3.5" />
          Перенести мастера
        </BaseButton>
      </template>
      <BaseButton v-else size="sm" :disabled="running" @click="close">Закрыть</BaseButton>
    </template>
  </BaseModal>
</template>
