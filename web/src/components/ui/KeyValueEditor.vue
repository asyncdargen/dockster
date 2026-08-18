<script setup lang="ts">
import { computed, ref } from 'vue'
import { Braces, Plus, Trash2, Eye, EyeOff } from 'lucide-vue-next'
import BaseButton from './BaseButton.vue'
import type { EnvVar } from '@/api/types'
import { envScope, expandValue, hasRef } from '@/utils/envExpand'

const props = withDefaults(
  defineProps<{
    modelValue: EnvVar[] | null
    /** Показывать колонку «секрет». */
    secrets?: boolean
    /** Показывать галочку включения строки. */
    toggles?: boolean
    /**
     * Переменные соседнего уровня (например, пространства) — по ним раскрывается
     * предпросмотр значений вида `${DATABASE_HOST}:${DATABASE_PORT}`.
     */
    scope?: Record<string, string>
    /** Раскрывать ссылки в значениях; для меток это ни к чему. */
    preview?: boolean
    keyPlaceholder?: string
    valuePlaceholder?: string
    /** Текст, когда список пуст: у меток и переменных он разный. */
    emptyText?: string
  }>(),
  {
    secrets: true,
    toggles: true,
    preview: true,
    scope: undefined,
    keyPlaceholder: 'KEY',
    valuePlaceholder: 'значение',
    emptyText: 'Переменных пока нет',
  },
)

const emit = defineEmits<{ 'update:modelValue': [EnvVar[]] }>()

const revealed = ref<Set<number>>(new Set())
const rows = computed(() => props.modelValue ?? [])

/** Записи, сделанные до появления флага, считаем включёнными. */
function isOn(row: EnvVar): boolean {
  return row.enabled !== false
}

function update(next: EnvVar[]): void {
  emit('update:modelValue', next)
}

function setKey(i: number, v: string): void {
  const next = rows.value.slice()
  next[i] = { ...next[i], key: v }
  update(next)
}

function setValue(i: number, v: string): void {
  const next = rows.value.slice()
  next[i] = { ...next[i], value: v }
  update(next)
}

function toggleSecret(i: number): void {
  const next = rows.value.slice()
  next[i] = { ...next[i], secret: !next[i].secret }
  update(next)
}

function toggleEnabled(i: number): void {
  const next = rows.value.slice()
  next[i] = { ...next[i], enabled: !isOn(next[i]) }
  update(next)
}

function add(): void {
  update([...rows.value, { key: '', value: '', secret: false, enabled: true }])
}

function removeRow(i: number): void {
  const next = rows.value.slice()
  next.splice(i, 1)
  update(next)
}

function toggleReveal(i: number): void {
  const s = new Set(revealed.value)
  if (s.has(i)) s.delete(i)
  else s.add(i)
  revealed.value = s
}

// --- предпросмотр составных значений ---

/** Что видно в поле: результат подстановки (по умолчанию) или исходная запись. */
const rawShown = ref<Set<number>>(new Set())

/** Своими значениями тоже можно ссылаться, поэтому список подмешивается к внешним. */
const scopeAll = computed<Record<string, string>>(() => ({
  ...(props.scope ?? {}),
  ...envScope(rows.value),
}))

function composite(row: EnvVar): boolean {
  return props.preview && hasRef(row.value)
}

function expanded(row: EnvVar): string {
  return expandValue(row.value, scopeAll.value, row.key)
}

function showsRaw(row: EnvVar, i: number): boolean {
  return !composite(row) || rawShown.value.has(i)
}

function toggleRaw(i: number): void {
  const s = new Set(rawShown.value)
  if (s.has(i)) s.delete(i)
  else s.add(i)
  rawShown.value = s
}

/**
 * Правка списком в формате .env: выключенная переменная выглядит закомментированной
 * строкой. Раскомментировал — включил, закомментировал — выключил.
 */
const bulk = ref('')
const bulkOpen = ref(false)

function toText(list: EnvVar[]): string {
  return list.map((r) => `${isOn(r) ? '' : '# '}${r.key}=${r.value}`).join('\n')
}

function openBulk(): void {
  bulk.value = toText(rows.value)
  bulkOpen.value = true
}

function applyBulk(): void {
  // Флаг «секрет» в тексте не выражается — восстанавливаем его по прежнему ключу.
  const wasSecret = new Map(rows.value.map((r) => [r.key, r.secret]))
  const parsed: EnvVar[] = []
  for (const raw of bulk.value.split('\n')) {
    let line = raw.trim()
    if (!line) continue
    let enabled = true
    if (line.startsWith('#')) {
      enabled = false
      line = line.replace(/^#+\s*/, '')
    }
    const i = line.indexOf('=')
    // Свободная заметка переменной не является — такую строку пропускаем.
    if (i <= 0) continue
    const key = line.slice(0, i).trim()
    if (!key) continue
    parsed.push({
      key,
      value: line.slice(i + 1).trim(),
      secret: wasSecret.get(key) ?? false,
      enabled,
    })
  }
  update(parsed)
  bulkOpen.value = false
}
</script>

<template>
  <div class="space-y-2">
    <div v-if="rows.length === 0" class="text-xs text-faint py-2">{{ emptyText }}</div>

    <div v-for="(row, i) in rows" :key="i" class="flex items-center gap-2">
      <input
        v-if="toggles"
        type="checkbox"
        class="accent-indigo-500 shrink-0"
        :title="isOn(row) ? 'Переменная включена' : 'Выключена: в compose не попадёт'"
        :checked="isOn(row)"
        @change="toggleEnabled(i)"
      />
      <input
        class="field font-mono text-xs flex-1 min-w-0"
        :class="isOn(row) ? '' : 'opacity-50'"
        :placeholder="keyPlaceholder"
        :value="row.key"
        @input="setKey(i, ($event.target as HTMLInputElement).value)"
      />
      <input
        v-if="showsRaw(row, i)"
        class="field font-mono text-xs flex-[1.6] min-w-0"
        :class="isOn(row) ? '' : 'opacity-50'"
        :placeholder="valuePlaceholder"
        :type="row.secret && !revealed.has(i) ? 'password' : 'text'"
        :value="row.value"
        autocomplete="off"
        @input="setValue(i, ($event.target as HTMLInputElement).value)"
      />
      <!-- Составное значение показываем подставленным: так видно, что реально уедет в стек -->
      <input
        v-else
        class="field font-mono text-xs flex-[1.6] min-w-0 cursor-pointer"
        :class="isOn(row) ? '' : 'opacity-50'"
        style="color: var(--c-accent)"
        readonly
        :type="row.secret && !revealed.has(i) ? 'password' : 'text'"
        :value="expanded(row)"
        :title="`Подставлено из: ${row.value}`"
        @click="toggleRaw(i)"
      />
      <button
        v-if="composite(row)"
        class="p-1.5 rounded-md shrink-0 hover:opacity-70"
        :style="rawShown.has(i) ? { color: 'var(--c-accent)' } : {}"
        :class="rawShown.has(i) ? '' : 'text-dim'"
        type="button"
        :title="rawShown.has(i) ? 'Показать подставленное значение' : 'Показать исходную запись'"
        @click="toggleRaw(i)"
      >
        <Braces class="w-3.5 h-3.5" />
      </button>
      <button
        v-if="secrets && row.secret"
        class="p-1.5 rounded-md text-dim hover:opacity-70 shrink-0"
        :title="revealed.has(i) ? 'Скрыть' : 'Показать'"
        type="button"
        @click="toggleReveal(i)"
      >
        <EyeOff v-if="revealed.has(i)" class="w-3.5 h-3.5" />
        <Eye v-else class="w-3.5 h-3.5" />
      </button>
      <label
        v-if="secrets"
        class="flex items-center gap-1 text-[11px] text-dim cursor-pointer shrink-0 select-none"
        title="Маскировать значение"
      >
        <input
          type="checkbox"
          class="accent-indigo-500"
          :checked="row.secret"
          @change="toggleSecret(i)"
        />
        секрет
      </label>
      <button
        class="p-1.5 rounded-md shrink-0 hover:opacity-70"
        style="color: #ef4444"
        type="button"
        title="Удалить"
        @click="removeRow(i)"
      >
        <Trash2 class="w-3.5 h-3.5" />
      </button>
    </div>

    <div class="flex items-center gap-2 pt-1">
      <BaseButton size="sm" @click="add">
        <Plus class="w-3.5 h-3.5" />
        Добавить
      </BaseButton>
      <BaseButton size="sm" variant="ghost" @click="bulkOpen ? (bulkOpen = false) : openBulk()">
        Редактировать списком
      </BaseButton>
    </div>

    <div v-if="bulkOpen" class="pt-1">
      <textarea
        v-model="bulk"
        class="field font-mono text-xs h-40"
        placeholder="KEY=VALUE&#10;# OTHER=123"
      />
      <p class="text-[11px] text-faint mt-1">
        Список заменяет текущий. Строка с <span class="font-mono">#</span> в начале — выключенная
        переменная; строки без <span class="font-mono">=</span> отбрасываются.
      </p>
      <div class="flex gap-2 mt-2">
        <BaseButton size="sm" variant="primary" @click="applyBulk">Применить</BaseButton>
        <BaseButton size="sm" @click="bulkOpen = false">Отмена</BaseButton>
      </div>
    </div>
  </div>
</template>
