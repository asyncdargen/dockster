<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Check, ChevronDown, X } from 'lucide-vue-next'

export interface Option {
  value: string
  label: string
}

const props = withDefaults(
  defineProps<{
    modelValue: string[] | null
    options: Option[]
    placeholder?: string
    /** Разрешить ввод произвольных значений. */
    allowCustom?: boolean
  }>(),
  { placeholder: 'Не выбрано', allowCustom: false },
)

const emit = defineEmits<{ 'update:modelValue': [string[]] }>()

const open = ref(false)
const query = ref('')
const root = ref<HTMLElement | null>(null)

const selected = computed(() => props.modelValue ?? [])

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  const base = props.options.filter((o) => !q || o.label.toLowerCase().includes(q))
  return base
})

const canAddCustom = computed(
  () =>
    props.allowCustom &&
    query.value.trim().length > 0 &&
    !props.options.some((o) => o.value === query.value.trim()) &&
    !selected.value.includes(query.value.trim()),
)

function toggle(v: string): void {
  const next = selected.value.includes(v)
    ? selected.value.filter((x) => x !== v)
    : [...selected.value, v]
  emit('update:modelValue', next)
}

function addCustom(): void {
  const v = query.value.trim()
  if (!v) return
  if (!selected.value.includes(v)) emit('update:modelValue', [...selected.value, v])
  query.value = ''
}

function remove(v: string): void {
  emit(
    'update:modelValue',
    selected.value.filter((x) => x !== v),
  )
}

function onDocClick(e: MouseEvent): void {
  if (root.value && !root.value.contains(e.target as Node)) open.value = false
}

onMounted(() => document.addEventListener('mousedown', onDocClick))
onBeforeUnmount(() => document.removeEventListener('mousedown', onDocClick))

function labelOf(v: string): string {
  return props.options.find((o) => o.value === v)?.label ?? v
}
</script>

<template>
  <div ref="root" class="relative">
    <button
      type="button"
      class="field flex items-center justify-between gap-2 text-left"
      @click="open = !open"
    >
      <span class="flex flex-wrap gap-1 min-w-0">
        <template v-if="selected.length">
          <span
            v-for="v in selected"
            :key="v"
            class="inline-flex items-center gap-1 text-xs px-1.5 py-0.5 rounded font-mono"
            style="background-color: var(--c-accent-soft); color: var(--c-accent)"
          >
            {{ labelOf(v) }}
            <X class="w-3 h-3 cursor-pointer" @click.stop="remove(v)" />
          </span>
        </template>
        <span v-else class="text-faint text-sm">{{ placeholder }}</span>
      </span>
      <ChevronDown class="w-4 h-4 shrink-0" style="color: var(--c-text-faint)" />
    </button>

    <div
      v-if="open"
      class="absolute z-30 mt-1 w-full card shadow-xl p-1 max-h-64 overflow-y-auto"
      style="background-color: var(--c-surface)"
    >
      <input
        v-model="query"
        class="field text-xs mb-1"
        placeholder="Поиск…"
        @keydown.enter.prevent="canAddCustom && addCustom()"
      />
      <button
        v-for="o in filtered"
        :key="o.value"
        type="button"
        class="w-full flex items-center justify-between gap-2 px-2 py-1.5 rounded-md text-sm text-left hover:opacity-80"
        :style="selected.includes(o.value) ? { backgroundColor: 'var(--c-surface-2)' } : {}"
        @click="toggle(o.value)"
      >
        <span class="truncate font-mono text-xs">{{ o.label }}</span>
        <Check
          v-if="selected.includes(o.value)"
          class="w-3.5 h-3.5 shrink-0"
          style="color: var(--c-accent)"
        />
      </button>
      <button
        v-if="canAddCustom"
        type="button"
        class="w-full px-2 py-1.5 rounded-md text-sm text-left"
        style="color: var(--c-accent)"
        @click="addCustom"
      >
        Добавить «{{ query.trim() }}»
      </button>
      <p v-if="!filtered.length && !canAddCustom" class="px-2 py-2 text-xs text-faint">
        Ничего не найдено
      </p>
    </div>
  </div>
</template>
