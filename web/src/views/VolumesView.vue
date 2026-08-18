<script setup lang="ts">
// Тома Docker: что есть на узле, кто их занимает, создание и удаление.
import { computed, ref } from 'vue'
import { Database, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import { api, errorMessage } from '@/api'
import type { DockerVolume } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { useConfirmStore } from '@/stores/confirm'
import { useToastStore } from '@/stores/toasts'

const confirm = useConfirmStore()
const toasts = useToastStore()

const volumes = ref<DockerVolume[]>([])
const loading = ref(true)
const error = ref('')
const query = ref('')

const createOpen = ref(false)
const newName = ref('')
const newDriver = ref('local')
const creating = ref(false)
const createError = ref('')

async function load(): Promise<void> {
  try {
    volumes.value = await api.volumes.list()
    error.value = ''
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

usePolling(load, 10_000)

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return volumes.value
  return volumes.value.filter((v) => v.name.toLowerCase().includes(q))
})

const usedCount = computed(() => volumes.value.filter((v) => (v.in_use_by ?? []).length).length)
const managedCount = computed(() => volumes.value.filter((v) => v.managed).length)

function fmtSize(bytes: number): string {
  if (bytes < 0) return '—'
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ']
  let n = bytes
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

async function create(): Promise<void> {
  const name = newName.value.trim()
  if (!name) {
    createError.value = 'Укажите имя тома'
    return
  }
  creating.value = true
  createError.value = ''
  try {
    await api.volumes.create({ name, driver: newDriver.value.trim() || undefined })
    createOpen.value = false
    newName.value = ''
    toasts.push('success', `Том ${name} создан`)
    await load()
  } catch (e) {
    createError.value = errorMessage(e)
  } finally {
    creating.value = false
  }
}

async function remove(v: DockerVolume): Promise<void> {
  const users = v.in_use_by ?? []
  const r = await confirm.ask({
    title: `Удалить том ${v.name}?`,
    text: users.length
      ? `Том занят: ${users.join(', ')}. Данные внутри будут потеряны безвозвратно.`
      : 'Данные внутри тома будут потеряны безвозвратно.',
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!r.ok) return
  try {
    await api.volumes.remove(v.name)
    toasts.push('success', `Том ${v.name} удалён`)
    await load()
  } catch (e) {
    toasts.push('error', 'Не удалось удалить том', errorMessage(e))
  }
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader title="Тома" subtitle="Именованные тома Docker на локальном узле">
      <div class="flex items-center gap-2">
        <BaseButton size="sm" @click="load">
          <RefreshCw class="w-3.5 h-3.5" />
          Обновить
        </BaseButton>
        <BaseButton variant="primary" size="sm" @click="createOpen = true">
          <Plus class="w-3.5 h-3.5" />
          Создать том
        </BaseButton>
      </div>
    </PageHeader>

    <div v-if="error" class="card p-4 text-sm" style="color: #f87171">{{ error }}</div>

    <LoadingBlock v-if="loading" text="Загружаем тома…" />

    <template v-else>
      <div class="grid grid-cols-2 sm:grid-cols-3 gap-3">
        <BaseCard>
          <p class="text-xs text-dim">Всего томов</p>
          <p class="text-2xl font-semibold mt-1">{{ volumes.length }}</p>
        </BaseCard>
        <BaseCard>
          <p class="text-xs text-dim">Используются</p>
          <p class="text-2xl font-semibold mt-1">{{ usedCount }}</p>
        </BaseCard>
        <BaseCard>
          <p class="text-xs text-dim">Созданы Dockster</p>
          <p class="text-2xl font-semibold mt-1">{{ managedCount }}</p>
        </BaseCard>
      </div>

      <input v-model="query" class="field text-sm" placeholder="Поиск по имени" />

      <BaseCard v-if="filtered.length" :padded="false">
        <div class="overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-dim">
                <th class="px-4 py-2.5 font-medium">Имя</th>
                <th class="px-4 py-2.5 font-medium">Driver</th>
                <th class="px-4 py-2.5 font-medium">Размер</th>
                <th class="px-4 py-2.5 font-medium">Используется</th>
                <th class="px-4 py-2.5"></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="v in filtered" :key="v.name" class="border-t" style="border-color: var(--c-border)">
                <td class="px-4 py-2.5 font-mono text-xs break-all">
                  {{ v.name }}
                  <span v-if="v.managed" class="ml-1.5 text-[10px] text-faint">dockster</span>
                </td>
                <td class="px-4 py-2.5 text-xs text-dim">{{ v.driver }}</td>
                <td class="px-4 py-2.5 text-xs text-dim whitespace-nowrap">{{ fmtSize(v.size) }}</td>
                <td class="px-4 py-2.5">
                  <div v-if="(v.in_use_by ?? []).length" class="flex flex-wrap gap-1">
                    <span
                      v-for="u in v.in_use_by ?? []"
                      :key="u"
                      class="px-1.5 py-0.5 rounded-md text-[11px] font-mono"
                      style="background-color: var(--c-accent-soft); color: var(--c-accent)"
                    >
                      {{ u }}
                    </span>
                  </div>
                  <span v-else class="text-xs text-faint">свободен</span>
                </td>
                <td class="px-4 py-2.5 text-right">
                  <button
                    type="button"
                    class="p-1.5 rounded-md hover:opacity-70"
                    style="color: #ef4444"
                    title="Удалить том"
                    @click="remove(v)"
                  >
                    <Trash2 class="w-3.5 h-3.5" />
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </BaseCard>

      <div v-else class="card">
        <EmptyState
          title="Томов нет"
          text="Именованные тома появятся здесь после запуска стеков."
          :icon="Database"
        />
      </div>
    </template>

    <BaseModal v-model="createOpen" title="Новый том">
      <div class="space-y-3">
        <div>
          <label class="label">Имя</label>
          <input v-model="newName" class="field font-mono text-xs" placeholder="pgdata" />
        </div>
        <div>
          <label class="label">Driver</label>
          <input v-model="newDriver" class="field font-mono text-xs" placeholder="local" />
        </div>
        <p v-if="createError" class="text-xs" style="color: #f87171">{{ createError }}</p>
      </div>
      <template #footer>
        <BaseButton @click="createOpen = false">Отмена</BaseButton>
        <BaseButton variant="primary" :loading="creating" @click="create">Создать</BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
