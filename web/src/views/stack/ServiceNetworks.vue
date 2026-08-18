<script setup lang="ts">
// Сети сервиса: к каким сетям подключён и под какими алиасами он в них виден.
import { computed } from 'vue'
import { Plus, Trash2 } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import MultiSelect from '@/components/ui/MultiSelect.vue'
import type { NetworkAttachment } from '@/utils/composeModel'

const props = defineProps<{
  modelValue: NetworkAttachment[]
  /** Сети, объявленные в стеке, — для выпадающего списка. */
  options: string[]
  /** Алиас, который Dockster проставит сам при деплое (показываем как подсказку). */
  managedAlias?: string
}>()
const emit = defineEmits<{ 'update:modelValue': [NetworkAttachment[]] }>()

const listId = 'stack-network-names'

/** Сети, которые ещё не подключены, — их предлагаем в первую очередь. */
const free = computed(() => {
  const used = new Set(props.modelValue.map((a) => a.name))
  return props.options.filter((o) => !used.has(o))
})

function update(list: NetworkAttachment[]): void {
  emit('update:modelValue', list)
}

function add(): void {
  update([...props.modelValue, { name: free.value[0] ?? '', aliases: [], extra: {} }])
}

function remove(i: number): void {
  const list = props.modelValue.slice()
  list.splice(i, 1)
  update(list)
}

function setName(i: number, name: string): void {
  const list = props.modelValue.slice()
  list[i] = { ...list[i], name }
  update(list)
}

function setAliases(i: number, aliases: string[] | null): void {
  const list = props.modelValue.slice()
  list[i] = { ...list[i], aliases: aliases ?? [] }
  update(list)
}

/** Прочие поля из map-формы (ipv4_address и т. п.) — показываем, чтобы не выглядели пропавшими. */
function extraSummary(a: NetworkAttachment): string {
  return Object.entries(a.extra)
    .map(([k, v]) => `${k}: ${String(v)}`)
    .join(', ')
}
</script>

<template>
  <div class="space-y-2">
    <div
      v-for="(a, i) in props.modelValue"
      :key="i"
      class="rounded-lg p-2.5 space-y-2"
      style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
    >
      <div class="flex items-center gap-2">
        <input
          :value="a.name"
          class="field font-mono text-xs flex-1"
          :list="listId"
          placeholder="имя сети"
          @input="setName(i, ($event.target as HTMLInputElement).value)"
        />
        <button
          type="button"
          class="p-1.5 rounded-md shrink-0 hover:opacity-70"
          style="color: #ef4444"
          title="Отключить от сети"
          @click="remove(i)"
        >
          <Trash2 class="w-3.5 h-3.5" />
        </button>
      </div>

      <div>
        <label class="label text-[11px]">Алиасы в этой сети</label>
        <MultiSelect
          :model-value="a.aliases"
          :options="a.aliases.map((x) => ({ value: x, label: x }))"
          allow-custom
          placeholder="Только имя сервиса"
          @update:model-value="setAliases(i, $event)"
        />
      </div>

      <p v-if="extraSummary(a)" class="text-[11px] text-faint font-mono">{{ extraSummary(a) }}</p>
    </div>

    <p v-if="!props.modelValue.length" class="text-xs text-faint">
      Сети не заданы — сервис попадёт в сеть default.
    </p>

    <p v-if="props.managedAlias" class="text-[11px] text-faint">
      В общие сети Dockster дополнительно добавит алиас
      <span class="font-mono">{{ props.managedAlias }}</span> при деплое.
    </p>

    <BaseButton size="sm" @click="add">
      <Plus class="w-3.5 h-3.5" />
      Подключить к сети
    </BaseButton>

    <datalist :id="listId">
      <option v-for="o in props.options" :key="o" :value="o" />
    </datalist>
  </div>
</template>
