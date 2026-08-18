<script setup lang="ts">
// Редактор секций `networks:` и `volumes:` верхнего уровня.
// Без него ссылки сервисов и объявления расходятся, и compose-проект становится невалидным.
import { computed } from 'vue'
import { Link2, Plus, Trash2 } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import type { ResourceDef } from '@/utils/composeModel'

const props = defineProps<{
  modelValue: ResourceDef[]
  kind: 'network' | 'volume'
  /** Что реально есть в Docker — подсказка при подключении внешнего ресурса. */
  existing?: string[]
  /** Ключи, на которые ссылаются сервисы, но которых нет в секции. */
  missing?: string[]
  /** Ключ ресурса → сервисы, которые его используют. */
  usage?: Record<string, string[]>
}>()
const emit = defineEmits<{ 'update:modelValue': [ResourceDef[]] }>()

const isNetwork = computed(() => props.kind === 'network')
const listId = computed(() => `existing-${props.kind}s`)

const title = computed(() => (isNetwork.value ? 'Сети стека' : 'Тома стека'))
const emptyText = computed(() =>
  isNetwork.value
    ? 'Своих сетей нет — сервисы используют сеть default.'
    : 'Именованных томов нет.',
)

function update(list: ResourceDef[]): void {
  emit('update:modelValue', list)
}

function add(key = ''): void {
  update([...props.modelValue, { key, name: '', external: false, driver: '', extra: {} }])
}

/** Объявить ресурс, на который уже ссылается сервис. */
function declare(key: string): void {
  add(key)
}

function remove(i: number): void {
  const list = props.modelValue.slice()
  list.splice(i, 1)
  update(list)
}

function patch(i: number, part: Partial<ResourceDef>): void {
  const list = props.modelValue.slice()
  list[i] = { ...list[i], ...part }
  update(list)
}

function usersOf(key: string): string[] {
  return props.usage?.[key] ?? []
}
</script>

<template>
  <div class="space-y-3">
    <div>
      <label class="label">{{ title }}</label>
      <p class="text-[11px] text-faint">
        <template v-if="isNetwork">
          External — сеть уже создана вне стека (например общая сеть Dockster); Dockster её не
          создаёт, а подключается.
        </template>
        <template v-else>
          External — том создан вне стека; при удалении стека такой том не трогается.
        </template>
      </p>
    </div>

    <!-- Ресурсы, на которые ссылаются сервисы, но которых нет в секции -->
    <div
      v-if="props.missing?.length"
      class="rounded-lg p-3 text-xs"
      style="background-color: rgba(245, 158, 11, 0.12); border: 1px solid rgba(245, 158, 11, 0.35)"
    >
      <p class="font-medium" style="color: #f59e0b">Не объявлены, но используются сервисами</p>
      <div class="flex flex-wrap gap-2 mt-2">
        <button
          v-for="m in props.missing"
          :key="m"
          type="button"
          class="px-2 py-1 rounded-md font-mono text-[11px] flex items-center gap-1.5 hover:opacity-80"
          style="background-color: var(--c-surface)"
          @click="declare(m)"
        >
          <Plus class="w-3 h-3" />
          {{ m }}
        </button>
      </div>
      <p class="text-faint mt-2">
        Пока ресурс не объявлен, docker compose откажется поднимать стек.
      </p>
    </div>

    <div class="space-y-2">
      <div
        v-for="(r, i) in props.modelValue"
        :key="i"
        class="rounded-lg p-2.5 space-y-2"
        style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
      >
        <div class="flex items-center gap-2">
          <input
            :value="r.key"
            class="field font-mono text-xs flex-1"
            :placeholder="isNetwork ? 'backend' : 'pgdata'"
            @input="patch(i, { key: ($event.target as HTMLInputElement).value })"
          />
          <label
            class="flex items-center gap-1.5 text-xs cursor-pointer select-none shrink-0 px-1"
            :title="isNetwork ? 'Сеть создана вне стека' : 'Том создан вне стека'"
          >
            <input
              type="checkbox"
              class="accent-indigo-500"
              :checked="r.external"
              @change="patch(i, { external: ($event.target as HTMLInputElement).checked })"
            />
            external
          </label>
          <button
            type="button"
            class="p-1.5 rounded-md shrink-0 hover:opacity-70"
            style="color: #ef4444"
            title="Удалить"
            @click="remove(i)"
          >
            <Trash2 class="w-3.5 h-3.5" />
          </button>
        </div>

        <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
          <div>
            <label class="label text-[11px]">
              Имя в Docker
              <span class="text-faint">{{ r.external ? '' : '(необязательно)' }}</span>
            </label>
            <input
              :value="r.name"
              class="field font-mono text-xs"
              :list="r.external ? listId : undefined"
              :placeholder="r.external ? 'существующее имя' : 'генерируется из имени проекта'"
              @input="patch(i, { name: ($event.target as HTMLInputElement).value })"
            />
          </div>
          <div v-if="!r.external">
            <label class="label text-[11px]">Driver</label>
            <input
              :value="r.driver"
              class="field font-mono text-xs"
              :placeholder="isNetwork ? 'bridge' : 'local'"
              @input="patch(i, { driver: ($event.target as HTMLInputElement).value })"
            />
          </div>
        </div>

        <p v-if="usersOf(r.key).length" class="text-[11px] text-faint flex items-center gap-1.5">
          <Link2 class="w-3 h-3 shrink-0" />
          используют: {{ usersOf(r.key).join(', ') }}
        </p>
        <p v-else class="text-[11px] text-faint">не используется ни одним сервисом</p>
      </div>

      <p v-if="!props.modelValue.length" class="text-xs text-faint">{{ emptyText }}</p>

      <BaseButton size="sm" @click="add()">
        <Plus class="w-3.5 h-3.5" />
        {{ isNetwork ? 'Добавить сеть' : 'Добавить том' }}
      </BaseButton>
    </div>

    <datalist :id="listId">
      <option v-for="e in props.existing ?? []" :key="e" :value="e" />
    </datalist>
  </div>
</template>
