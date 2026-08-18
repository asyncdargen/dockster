<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ArrowDownToLine, Copy, Pause, Play, Search, Trash2 } from 'lucide-vue-next'
import { useToastStore } from '@/stores/toasts'

const props = withDefaults(
  defineProps<{
    lines: string[]
    height?: string
    /** Показывать селектор tail (число последних строк). */
    tail?: number
    live?: boolean
    title?: string
  }>(),
  { height: '24rem' },
)

const emit = defineEmits<{ 'update:tail': [number]; clear: [] }>()

const toasts = useToastStore()
const box = ref<HTMLElement | null>(null)
const autoscroll = ref(true)
const paused = ref(false)
const query = ref('')
const frozen = ref<string[]>([])

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return props.lines
  return props.lines.filter((l) => l.toLowerCase().includes(q))
})

const shown = computed(() => (paused.value ? frozen.value : filtered.value))

function togglePause(): void {
  paused.value = !paused.value
  if (paused.value) frozen.value = filtered.value.slice()
}

function scrollBottom(): void {
  const el = box.value
  if (el) el.scrollTop = el.scrollHeight
}

watch(
  () => shown.value.length,
  () => {
    if (autoscroll.value && !paused.value) void nextTick(scrollBottom)
  },
)

function onScroll(): void {
  const el = box.value
  if (!el) return
  // Если пользователь ушёл вверх — отключаем автоскролл
  const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
  if (!atBottom && autoscroll.value) autoscroll.value = false
}

async function copyAll(): Promise<void> {
  try {
    await navigator.clipboard.writeText(props.lines.join('\n'))
    toasts.success('Лог скопирован')
  } catch {
    toasts.error('Не удалось скопировать')
  }
}

const tailOptions = [100, 200, 500, 1000, 5000]

// Подсветка уровня строки по ключевым словам
function lineClass(l: string): string {
  const s = l.toLowerCase()
  if (/\berror\b|\bfatal\b|\bfailed\b|panic|✗/.test(s)) return 'log-error'
  if (/\bwarn(ing)?\b/.test(s)) return 'log-warn'
  if (/\bdone\b|\bsuccess(ful)?\b|started|✔|✓/.test(s)) return 'log-ok'
  return ''
}
</script>

<template>
  <div class="flex flex-col min-h-0" :style="{ height }">
    <div
      class="flex items-center gap-2 flex-wrap px-2 py-1.5 border rounded-t-lg"
      style="border-color: var(--c-border); background-color: var(--c-surface-2)"
    >
      <span v-if="title" class="text-xs font-medium truncate mr-1">{{ title }}</span>

      <div class="relative flex-1 min-w-[8rem] max-w-xs">
        <Search
          class="w-3.5 h-3.5 absolute left-2 top-1/2 -translate-y-1/2"
          style="color: var(--c-text-faint)"
        />
        <input v-model="query" class="field text-xs pl-7 py-1" placeholder="Поиск по логу" />
      </div>

      <span class="text-[11px] text-faint whitespace-nowrap">
        {{ shown.length }}<template v-if="query"> / {{ lines.length }}</template> строк
      </span>

      <div class="flex-1"></div>

      <label
        v-if="tail !== undefined"
        class="flex items-center gap-1 text-[11px] text-dim whitespace-nowrap"
      >
        tail
        <select
          class="field text-xs py-0.5 w-20"
          :value="tail"
          @change="emit('update:tail', Number(($event.target as HTMLSelectElement).value))"
        >
          <option v-for="t in tailOptions" :key="t" :value="t">{{ t }}</option>
        </select>
      </label>

      <label class="flex items-center gap-1 text-[11px] text-dim cursor-pointer select-none">
        <input v-model="autoscroll" type="checkbox" class="accent-indigo-500" />
        автоскролл
      </label>

      <button
        v-if="live"
        class="p-1 rounded-md text-dim hover:opacity-70"
        :title="paused ? 'Продолжить' : 'Пауза'"
        @click="togglePause"
      >
        <Play v-if="paused" class="w-3.5 h-3.5" />
        <Pause v-else class="w-3.5 h-3.5" />
      </button>
      <button class="p-1 rounded-md text-dim hover:opacity-70" title="Вниз" @click="autoscroll = true; scrollBottom()">
        <ArrowDownToLine class="w-3.5 h-3.5" />
      </button>
      <button class="p-1 rounded-md text-dim hover:opacity-70" title="Копировать" @click="copyAll">
        <Copy class="w-3.5 h-3.5" />
      </button>
      <button
        class="p-1 rounded-md text-dim hover:opacity-70"
        title="Очистить"
        @click="emit('clear')"
      >
        <Trash2 class="w-3.5 h-3.5" />
      </button>
    </div>

    <div
      ref="box"
      class="flex-1 min-h-0 overflow-auto border border-t-0 rounded-b-lg p-2 font-mono text-xs leading-[1.45]"
      style="border-color: var(--c-border); background-color: #0a0c10; color: #cdd3de"
      @scroll="onScroll"
    >
      <p v-if="!shown.length" class="text-faint p-2">Лог пуст</p>
      <div v-for="(l, i) in shown" :key="i" class="whitespace-pre-wrap break-all" :class="lineClass(l)">
        {{ l }}
      </div>
    </div>
  </div>
</template>

<style scoped>
.log-error {
  color: #f87171;
}
.log-warn {
  color: #fbbf24;
}
.log-ok {
  color: #4ade80;
}
</style>
