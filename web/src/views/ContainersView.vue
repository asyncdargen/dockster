<script setup lang="ts">
// Живая сводка потребления: сколько каждый контейнер ест CPU, памяти, сети и диска.
import { computed, ref } from 'vue'
import { Boxes, RefreshCw } from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { api, errorMessage } from '@/api'
import type { ContainerUsage, NodeUsage } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { formatBytes } from '@/utils/format'

type Row = ContainerUsage & { node: string }
type SortKey = 'cpu' | 'mem' | 'name'

const nodes = ref<NodeUsage[]>([])
const loading = ref(true)
const error = ref('')
const query = ref('')
const sortKey = ref<SortKey>('cpu')

async function load(): Promise<void> {
  try {
    nodes.value = (await api.containers.usage()) as NodeUsage[]
    error.value = ''
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

void load()
// Замер stats занимает около секунды на контейнер, поэтому опрашиваем нечасто.
usePolling(load, 8000, false)

const rows = computed<Row[]>(() => {
  const out: Row[] = []
  for (const n of nodes.value) {
    for (const c of n.containers ?? []) out.push({ ...c, node: n.node_name })
  }
  const q = query.value.trim().toLowerCase()
  const filtered = q
    ? out.filter(
        (r) =>
          r.name.toLowerCase().includes(q) ||
          r.project.toLowerCase().includes(q) ||
          r.service.toLowerCase().includes(q),
      )
    : out
  return filtered.sort((a, b) => {
    if (sortKey.value === 'name') return a.name.localeCompare(b.name)
    if (sortKey.value === 'mem') return (b.stats?.mem ?? 0) - (a.stats?.mem ?? 0)
    return (b.stats?.cpu ?? 0) - (a.stats?.cpu ?? 0)
  })
})

const totals = computed(() => {
  let cpu = 0
  let mem = 0
  for (const r of rows.value) {
    cpu += r.stats?.cpu ?? 0
    mem += r.stats?.mem ?? 0
  }
  return { cpu, mem, count: rows.value.length }
})

/** Лимит памяти, равный памяти хоста, докер отдаёт когда лимита нет. */
function memPercent(r: Row): number | null {
  if (!r.stats || !r.stats.mem_limit) return null
  return (r.stats.mem / r.stats.mem_limit) * 100
}

function barColor(p: number): string {
  if (p >= 90) return '#ef4444'
  if (p >= 70) return '#f59e0b'
  return 'var(--c-accent)'
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader title="Контейнеры" subtitle="Потребление ресурсов по всем узлам">
      <BaseButton size="sm" @click="load">
        <RefreshCw class="w-3.5 h-3.5" />
        Обновить
      </BaseButton>
    </PageHeader>

    <div v-if="error" class="card p-4 text-sm" style="color: #f87171">{{ error }}</div>

    <LoadingBlock v-if="loading" text="Снимаем показания…" />

    <template v-else>
      <div class="grid grid-cols-3 gap-3">
        <BaseCard>
          <p class="text-xs text-dim">Контейнеров</p>
          <p class="text-2xl font-semibold mt-1">{{ totals.count }}</p>
        </BaseCard>
        <BaseCard>
          <p class="text-xs text-dim">Суммарно CPU</p>
          <p class="text-2xl font-semibold mt-1">{{ totals.cpu.toFixed(1) }}%</p>
        </BaseCard>
        <BaseCard>
          <p class="text-xs text-dim">Суммарно память</p>
          <p class="text-2xl font-semibold mt-1">{{ formatBytes(totals.mem) }}</p>
        </BaseCard>
      </div>

      <div class="flex items-center gap-2 flex-wrap">
        <input v-model="query" class="field text-sm flex-1 min-w-48" placeholder="Поиск" />
        <div class="flex items-center gap-1">
          <span class="text-xs text-dim">сортировка:</span>
          <BaseButton
            v-for="s in [
              { key: 'cpu', label: 'CPU' },
              { key: 'mem', label: 'память' },
              { key: 'name', label: 'имя' },
            ]"
            :key="s.key"
            size="xs"
            :variant="sortKey === s.key ? 'primary' : 'default'"
            @click="sortKey = s.key as SortKey"
          >
            {{ s.label }}
          </BaseButton>
        </div>
      </div>

      <div v-for="n in nodes" :key="n.node_id">
        <p v-if="n.error" class="text-xs mb-1" style="color: #f87171">
          {{ n.node_name }}: {{ n.error }}
        </p>
      </div>

      <BaseCard v-if="rows.length" :padded="false">
        <div class="overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-dim">
                <th class="px-4 py-2.5 font-medium">Контейнер</th>
                <th class="px-4 py-2.5 font-medium">CPU</th>
                <th class="px-4 py-2.5 font-medium">Память</th>
                <th class="px-4 py-2.5 font-medium">Сеть ↓/↑</th>
                <th class="px-4 py-2.5 font-medium">Диск ч/з</th>
                <th class="px-4 py-2.5 font-medium">PIDs</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="r in rows"
                :key="r.id"
                class="border-t"
                style="border-color: var(--c-border)"
              >
                <td class="px-4 py-2.5">
                  <div class="flex items-center gap-2">
                    <StatusBadge :status="r.state" dot size="xs" />
                    <div class="min-w-0">
                      <p class="font-mono text-xs truncate">{{ r.name }}</p>
                      <p class="text-[11px] text-faint truncate">
                        {{ r.project || '—' }}<template v-if="r.service"> · {{ r.service }}</template>
                        · {{ r.node }}
                      </p>
                    </div>
                  </div>
                </td>
                <td class="px-4 py-2.5 w-40">
                  <template v-if="r.stats">
                    <div class="flex items-center gap-2">
                      <div
                        class="h-1.5 rounded-full flex-1 overflow-hidden"
                        style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.15))"
                      >
                        <div
                          class="h-full rounded-full"
                          :style="{
                            width: Math.min(100, r.stats.cpu) + '%',
                            backgroundColor: barColor(r.stats.cpu),
                          }"
                        />
                      </div>
                      <span class="text-xs font-mono w-12 text-right">
                        {{ r.stats.cpu.toFixed(1) }}%
                      </span>
                    </div>
                  </template>
                  <span v-else class="text-xs text-faint">{{ r.error ? 'н/д' : '—' }}</span>
                </td>
                <td class="px-4 py-2.5 w-48">
                  <template v-if="r.stats">
                    <div class="flex items-center gap-2">
                      <div
                        class="h-1.5 rounded-full flex-1 overflow-hidden"
                        style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.15))"
                      >
                        <div
                          class="h-full rounded-full"
                          :style="{
                            width: Math.min(100, memPercent(r) ?? 0) + '%',
                            backgroundColor: barColor(memPercent(r) ?? 0),
                          }"
                        />
                      </div>
                      <span class="text-xs font-mono whitespace-nowrap">
                        {{ formatBytes(r.stats.mem) }}
                        <span class="text-faint">
                          / {{ r.stats.mem_limit ? formatBytes(r.stats.mem_limit) : '∞' }}
                        </span>
                      </span>
                    </div>
                  </template>
                  <span v-else class="text-xs text-faint">—</span>
                </td>
                <td class="px-4 py-2.5 text-xs font-mono whitespace-nowrap text-dim">
                  <template v-if="r.stats">
                    {{ formatBytes(r.stats.net_rx) }} / {{ formatBytes(r.stats.net_tx) }}
                  </template>
                  <template v-else>—</template>
                </td>
                <td class="px-4 py-2.5 text-xs font-mono whitespace-nowrap text-dim">
                  <template v-if="r.stats">
                    {{ formatBytes(r.stats.blk_read) }} / {{ formatBytes(r.stats.blk_write) }}
                  </template>
                  <template v-else>—</template>
                </td>
                <td class="px-4 py-2.5 text-xs font-mono text-dim">
                  {{ r.stats?.pids ?? '—' }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </BaseCard>

      <div v-else class="card">
        <EmptyState
          title="Запущенных контейнеров нет"
          text="Здесь появится потребление ресурсов, когда стеки заработают."
          :icon="Boxes"
        />
      </div>

      <p class="text-[11px] text-faint">
        Замер снимается раз в 8 секунд: docker считает загрузку CPU по дельте, и на каждый
        контейнер уходит около секунды. Память показана без страничного кэша — так же, как в
        <span class="font-mono">docker stats</span>. Лимит «∞» означает, что лимит не задан;
        задать его можно в редакторе сервисов.
      </p>
    </template>
  </div>
</template>
