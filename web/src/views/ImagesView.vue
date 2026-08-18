<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ArrowDown, ArrowUp, HardDrive, Search, Trash2 } from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import { api, errorMessage } from '@/api'
import type { DockerImage } from '@/api/types'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { usePolling } from '@/composables/usePolling'
import { formatBytes, formatDate, formatRelative, shortId } from '@/utils/format'

const toasts = useToastStore()
const confirm = useConfirmStore()

const items = ref<DockerImage[]>([])
const loading = ref(true)
const pruning = ref(false)
const query = ref('')

type SortKey = 'size' | 'created'
const sortKey = ref<SortKey>('size')
const sortDesc = ref(true)

/** Образ без тегов (висячий). */
function isDangling(img: DockerImage): boolean {
  const tags = (img.tags ?? []).filter((t) => t && t !== '<none>:<none>')
  return tags.length === 0
}

function tagsOf(img: DockerImage): string[] {
  return (img.tags ?? []).filter((t) => t && t !== '<none>:<none>')
}

const totalSize = computed(() => items.value.reduce((acc, i) => acc + (i.size || 0), 0))
const usedCount = computed(() => items.value.filter((i) => i.used).length)
const danglingCount = computed(() => items.value.filter(isDangling).length)

const visible = computed(() => {
  const q = query.value.trim().toLowerCase()
  const list = q
    ? items.value.filter(
        (i) =>
          tagsOf(i).some((t) => t.toLowerCase().includes(q)) ||
          shortId(i.id).toLowerCase().includes(q),
      )
    : items.value.slice()
  const dir = sortDesc.value ? -1 : 1
  return list.sort((a, b) => {
    const va = sortKey.value === 'size' ? a.size : new Date(a.created).getTime()
    const vb = sortKey.value === 'size' ? b.size : new Date(b.created).getTime()
    return (va - vb) * dir
  })
})

function toggleSort(key: SortKey): void {
  if (sortKey.value === key) sortDesc.value = !sortDesc.value
  else {
    sortKey.value = key
    sortDesc.value = true
  }
}

async function load(): Promise<void> {
  items.value = (await api.images.list()) ?? []
}

async function prune(): Promise<void> {
  const res = await confirm.ask({
    title: 'Очистить образы?',
    text: 'Неиспользуемые образы будут удалены из Docker.',
    confirmLabel: 'Очистить',
    danger: true,
    checkbox: {
      label: 'Только dangling (висячие)',
      hint: 'Снимите галочку, чтобы удалить все образы, не привязанные к контейнерам',
      default: true,
    },
  })
  if (!res.ok) return
  pruning.value = true
  try {
    const r = await api.images.prune(res.checked)
    toasts.success('Очистка завершена', `${formatBytes(r.reclaimed)} освобождено`)
    await load()
  } catch (e) {
    toasts.error('Не удалось очистить образы', errorMessage(e))
  } finally {
    pruning.value = false
  }
}

onMounted(async () => {
  try {
    await load()
  } catch (e) {
    toasts.error('Не удалось загрузить образы', errorMessage(e))
  } finally {
    loading.value = false
  }
})

usePolling(load, 10000, false)
</script>

<template>
  <div>
    <PageHeader title="Образы" subtitle="Docker-образы на хосте">
      <template #actions>
        <BaseButton size="sm" variant="danger" :loading="pruning" @click="prune">
          <Trash2 class="w-4 h-4" />
          Очистить неиспользуемые
        </BaseButton>
      </template>
    </PageHeader>

    <div class="grid grid-cols-2 lg:grid-cols-4 gap-3 mb-4">
      <div class="card px-4 py-3">
        <p class="text-xs text-dim">Всего образов</p>
        <p class="text-lg font-semibold font-mono mt-0.5">{{ items.length }}</p>
      </div>
      <div class="card px-4 py-3">
        <p class="text-xs text-dim">Суммарный размер</p>
        <p class="text-lg font-semibold font-mono mt-0.5">{{ formatBytes(totalSize) }}</p>
      </div>
      <div class="card px-4 py-3">
        <p class="text-xs text-dim">Используется</p>
        <p class="text-lg font-semibold font-mono mt-0.5" style="color: #22c55e">{{ usedCount }}</p>
      </div>
      <div class="card px-4 py-3">
        <p class="text-xs text-dim">Висячих</p>
        <p class="text-lg font-semibold font-mono mt-0.5" style="color: #eab308">
          {{ danglingCount }}
        </p>
      </div>
    </div>

    <div class="relative mb-3 max-w-xs">
      <Search
        class="w-4 h-4 absolute left-2.5 top-1/2 -translate-y-1/2"
        style="color: var(--c-text-faint)"
      />
      <input v-model="query" class="field pl-8" placeholder="Поиск по тегу" />
    </div>

    <LoadingBlock v-if="loading" />

    <div v-else-if="!items.length" class="card">
      <EmptyState title="Образов нет" text="Docker не сообщил ни одного образа." :icon="HardDrive" />
    </div>

    <div v-else-if="!visible.length" class="card">
      <EmptyState title="Ничего не найдено" :text="`По запросу «${query}» образов нет.`" :icon="Search" />
    </div>

    <div v-else class="card overflow-x-auto">
      <table class="w-full text-sm">
        <thead>
          <tr class="text-xs text-dim border-b" style="border-color: var(--c-border)">
            <th class="text-left font-medium px-3 py-2">Теги</th>
            <th class="text-left font-medium px-3 py-2">ID</th>
            <th class="text-right font-medium px-3 py-2">
              <button class="inline-flex items-center gap-1 hover:opacity-80" @click="toggleSort('size')">
                Размер
                <component
                  :is="sortDesc ? ArrowDown : ArrowUp"
                  v-if="sortKey === 'size'"
                  class="w-3 h-3"
                />
              </button>
            </th>
            <th class="text-left font-medium px-3 py-2">
              <button
                class="inline-flex items-center gap-1 hover:opacity-80"
                @click="toggleSort('created')"
              >
                Создан
                <component
                  :is="sortDesc ? ArrowDown : ArrowUp"
                  v-if="sortKey === 'created'"
                  class="w-3 h-3"
                />
              </button>
            </th>
            <th class="text-left font-medium px-3 py-2">Статус</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="img in visible"
            :key="img.id"
            class="border-b last:border-0 img-row"
            style="border-color: var(--c-border)"
          >
            <td class="px-3 py-2">
              <div v-if="tagsOf(img).length" class="flex flex-wrap gap-1">
                <span
                  v-for="t in tagsOf(img)"
                  :key="t"
                  class="font-mono text-[11px] px-1.5 py-0.5 rounded"
                  style="background-color: var(--c-surface-2)"
                >
                  {{ t }}
                </span>
              </div>
              <span v-else class="font-mono text-xs text-faint">
                &lt;none&gt; · {{ shortId(img.id) }}
              </span>
            </td>
            <td class="px-3 py-2 font-mono text-xs text-dim">{{ shortId(img.id) }}</td>
            <td class="px-3 py-2 text-right font-mono text-xs whitespace-nowrap">
              {{ formatBytes(img.size) }}
            </td>
            <td class="px-3 py-2 whitespace-nowrap">
              <span class="text-xs">{{ formatDate(img.created) }}</span>
              <span class="text-xs text-faint ml-1.5">{{ formatRelative(img.created) }}</span>
            </td>
            <td class="px-3 py-2">
              <StatusBadge
                :status="img.used ? 'running' : 'stopped'"
                :label="img.used ? 'используется' : 'не используется'"
                size="xs"
              />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.img-row:hover {
  background-color: var(--c-surface-2);
}
</style>
