<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import {
  Activity,
  Boxes,
  CircleStop,
  Container as ContainerIcon,
  HardDrive,
  Layers,
  Play,
  RefreshCw,
  RotateCw,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import LiveChart from '@/components/ui/LiveChart.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import DeploymentPanel from '@/components/DeploymentPanel.vue'
import { api, errorMessage } from '@/api'
import { useSpacesStore } from '@/stores/spaces'
import { useStacksStore } from '@/stores/stacks'
import { useSystemStore } from '@/stores/system'
import { useToastStore } from '@/stores/toasts'
import { usePolling } from '@/composables/usePolling'
import { DOWN_HINT, isStackUp, useStackActions } from '@/composables/useStackActions'
import { formatBytes, formatDuration, formatRelative } from '@/utils/format'
import type { Deployment } from '@/api/types'

const spaces = useSpacesStore()
const stacks = useStacksStore()
const system = useSystemStore()
const toasts = useToastStore()
const { deploymentId, run, closePanel } = useStackActions()

const deployments = ref<Deployment[]>([])
const loading = ref(true)

let unsubscribe: (() => void) | null = null

async function loadAll(silent = false): Promise<void> {
  try {
    await Promise.all([
      spaces.fetchAll(true),
      stacks.fetchAll(undefined, true),
      api.deployments.list({ limit: 10 }).then((d) => (deployments.value = d ?? [])),
      system.fetchInfo(),
    ])
  } catch (e) {
    if (!silent) toasts.error('Не удалось загрузить сводку', errorMessage(e))
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void loadAll()
  unsubscribe = system.subscribeStats()
})

onBeforeUnmount(() => {
  unsubscribe?.()
  unsubscribe = null
})

usePolling(() => loadAll(true), 5000, false)

// --- сводные показатели ---

const containersRunning = computed(
  () => system.last?.containers_running ?? system.info?.containers.running ?? 0,
)
const containersTotal = computed(() => system.info?.containers.total ?? 0)

const stacksRunning = computed(() => stacks.items.filter((s) => s.status === 'running').length)

const cpuSeries = computed(() => system.stats.map((p) => p.cpu))
const memSeries = computed(() =>
  system.stats.map((p) => (p.memTotal > 0 ? (p.memUsed / p.memTotal) * 100 : 0)),
)

const chartSeries = computed(() => [
  {
    label: 'CPU',
    color: '#6366f1',
    values: cpuSeries.value,
    current: `${(system.last?.cpu_percent ?? 0).toFixed(1)}%`,
  },
  {
    label: 'RAM',
    color: '#22c55e',
    values: memSeries.value,
    current: system.last
      ? `${formatBytes(system.last.mem_used)} / ${formatBytes(system.last.mem_total)}`
      : '—',
  },
])

const tiles = computed(() => [
  {
    label: 'Пространства',
    value: String(spaces.items.length),
    icon: Boxes,
    to: '/spaces',
    hint: `${spaces.items.reduce((a, s) => a + (s.stacks_count ?? 0), 0)} стеков внутри`,
  },
  {
    label: 'Стеки',
    value: String(stacks.items.length),
    icon: Layers,
    to: '/stacks',
    hint: `${stacksRunning.value} работает`,
  },
  {
    label: 'Контейнеры',
    value: `${containersRunning.value} / ${containersTotal.value}`,
    icon: ContainerIcon,
    to: '/stacks',
    hint: 'running / всего',
  },
  {
    label: 'Образы',
    value: String(system.info?.images ?? 0),
    icon: HardDrive,
    to: '/images',
    hint: system.info?.docker_version ? `Docker ${system.info.docker_version}` : '',
  },
])

async function quickAction(
  stackId: number,
  action: 'up' | 'down' | 'restart' | 'update',
): Promise<void> {
  const id = await run(stackId, action)
  if (id) void loadAll(true)
}
</script>

<template>
  <div>
    <PageHeader title="Обзор" subtitle="Состояние хоста, стеков и последних деплоев">
      <template #actions>
        <BaseButton size="sm" @click="loadAll()">
          <RefreshCw class="w-3.5 h-3.5" />
          Обновить
        </BaseButton>
      </template>
    </PageHeader>

    <!-- Плитки -->
    <div class="grid grid-cols-2 xl:grid-cols-4 gap-3 mb-4">
      <RouterLink v-for="t in tiles" :key="t.label" :to="t.to" class="card p-4 block">
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <p class="text-xs text-dim">{{ t.label }}</p>
            <p class="text-2xl font-semibold mt-1 tabular-nums">{{ t.value }}</p>
            <p v-if="t.hint" class="text-[11px] text-faint mt-0.5 truncate">{{ t.hint }}</p>
          </div>
          <component :is="t.icon" class="w-4 h-4 shrink-0" style="color: var(--c-accent)" />
        </div>
      </RouterLink>
    </div>

    <div class="grid grid-cols-1 xl:grid-cols-3 gap-4">
      <!-- Метрики хоста -->
      <BaseCard class="xl:col-span-2" title="Нагрузка хоста">
        <template #actions>
          <span class="flex items-center gap-1.5 text-[11px] text-faint">
            <span
              class="w-1.5 h-1.5 rounded-full"
              :style="{ backgroundColor: system.streaming ? '#22c55e' : '#8b93a1' }"
            />
            {{ system.streaming ? 'живые данные' : 'нет потока' }}
          </span>
        </template>
        <LiveChart :series="chartSeries" :height="140" />

        <div class="grid grid-cols-2 sm:grid-cols-4 gap-3 mt-4 text-xs">
          <div>
            <p class="text-faint">Docker</p>
            <p class="font-mono mt-0.5">{{ system.info?.docker_version || '—' }}</p>
          </div>
          <div>
            <p class="text-faint">Compose</p>
            <p class="font-mono mt-0.5">{{ system.info?.compose_version || '—' }}</p>
          </div>
          <div>
            <p class="text-faint">CPU / RAM</p>
            <p class="font-mono mt-0.5">
              {{ system.info?.cpu ?? '—' }} × {{ formatBytes(system.info?.mem_total) }}
            </p>
          </div>
          <div>
            <p class="text-faint">ОС</p>
            <p class="font-mono mt-0.5 truncate">{{ system.info?.os || '—' }}</p>
          </div>
        </div>
      </BaseCard>

      <!-- Последние деплои -->
      <BaseCard title="Последние деплои" :padded="false">
        <div v-if="!deployments.length" class="p-4">
          <p class="text-xs text-faint">Деплоев ещё не было</p>
        </div>
        <ul v-else class="divide-y" style="border-color: var(--c-border)">
          <li
            v-for="d in deployments"
            :key="d.id"
            class="px-4 py-2.5 flex items-center gap-3"
            style="border-color: var(--c-border)"
          >
            <StatusBadge :status="d.status" size="xs" />
            <div class="min-w-0 flex-1">
              <RouterLink
                :to="`/stacks/${d.stack_id}`"
                class="text-xs font-medium truncate block hover:underline"
              >
                {{ d.stack_name || `Стек #${d.stack_id}` }}
              </RouterLink>
              <p class="text-[11px] text-faint truncate">
                <span class="font-mono">{{ d.kind }}</span>
                · {{ formatRelative(d.started_at) }}
                <template v-if="d.duration_ms"> · {{ formatDuration(d.duration_ms) }}</template>
              </p>
            </div>
            <button
              class="text-[11px] shrink-0 hover:underline"
              style="color: var(--c-accent)"
              @click="deploymentId = d.id"
            >
              лог
            </button>
          </li>
        </ul>
      </BaseCard>
    </div>

    <!-- Стеки -->
    <BaseCard class="mt-4" title="Стеки" :padded="false">
      <template #actions>
        <RouterLink to="/stacks" class="text-xs hover:underline" style="color: var(--c-accent)">
          Все стеки
        </RouterLink>
      </template>

      <EmptyState
        v-if="!loading && !stacks.items.length"
        title="Стеков пока нет"
        text="Создайте пространство и добавьте в него первый compose-стек"
        :icon="Layers"
      >
        <RouterLink to="/spaces">
          <BaseButton size="sm" variant="primary">К пространствам</BaseButton>
        </RouterLink>
      </EmptyState>

      <div v-else class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs text-faint">
              <th class="font-medium px-4 py-2">Стек</th>
              <th class="font-medium px-4 py-2">Проект</th>
              <th class="font-medium px-4 py-2">Статус</th>
              <th class="font-medium px-4 py-2">Контейнеры</th>
              <th class="font-medium px-4 py-2">Деплой</th>
              <th class="font-medium px-4 py-2 text-right">Действия</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="s in stacks.items"
              :key="s.id"
              class="border-t"
              style="border-color: var(--c-border)"
            >
              <td class="px-4 py-2">
                <RouterLink :to="`/stacks/${s.id}`" class="font-medium hover:underline">
                  {{ s.name }}
                </RouterLink>
                <p class="text-[11px] text-faint">{{ s.space_slug }}</p>
              </td>
              <td class="px-4 py-2 font-mono text-xs text-dim">{{ s.project }}</td>
              <td class="px-4 py-2"><StatusBadge :status="s.status" /></td>
              <td class="px-4 py-2 tabular-nums text-xs">{{ s.running }} / {{ s.total }}</td>
              <td class="px-4 py-2 text-xs text-dim">{{ formatRelative(s.last_deployed_at) }}</td>
              <td class="px-4 py-2">
                <div class="flex items-center justify-end gap-1">
                  <BaseButton
                    v-if="isStackUp(s.status)"
                    size="xs"
                    :title="DOWN_HINT"
                    @click="quickAction(s.id, 'down')"
                  >
                    <CircleStop class="w-3 h-3" />
                  </BaseButton>
                  <BaseButton v-else size="xs" title="Запустить" @click="quickAction(s.id, 'up')">
                    <Play class="w-3 h-3" />
                  </BaseButton>
                  <BaseButton size="xs" title="Перезапустить" @click="quickAction(s.id, 'restart')">
                    <RotateCw class="w-3 h-3" />
                  </BaseButton>
                  <BaseButton size="xs" title="Обновить образы" @click="quickAction(s.id, 'update')">
                    <Activity class="w-3 h-3" />
                  </BaseButton>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </BaseCard>

    <DeploymentPanel
      :deployment-id="deploymentId"
      @close="closePanel"
      @finished="loadAll(true)"
    />
  </div>
</template>
