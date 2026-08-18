<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import {
  AlertTriangle,
  CircleStop,
  Layers,
  MoveRight,
  Play,
  Plus,
  RefreshCw,
  RotateCw,
  Search,
  Trash2,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import StackFormModal from '@/components/StackFormModal.vue'
import DeploymentPanel from '@/components/DeploymentPanel.vue'
import { api, errorMessage } from '@/api'
import type {
  ClusterNode,
  DeploymentStatus,
  MigrationPlan,
  Stack,
  StackAction,
} from '@/api/types'
import { useStacksStore } from '@/stores/stacks'
import { useSpacesStore } from '@/stores/spaces'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { usePolling } from '@/composables/usePolling'
import { DOWN_HINT, isStackUp, useStackActions } from '@/composables/useStackActions'
import { formatRelative } from '@/utils/format'

const stacks = useStacksStore()
const spaces = useSpacesStore()
const toasts = useToastStore()
const confirm = useConfirmStore()
const { deploymentId, busy, run, closePanel } = useStackActions()

const spaceFilter = ref<number>(0)
const query = ref('')
const modalOpen = ref(false)
const removingId = ref<number | null>(null)

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return stacks.items
    .filter((s) => (spaceFilter.value ? s.space_id === spaceFilter.value : true))
    .filter((s) => (q ? s.name.toLowerCase().includes(q) || s.project.includes(q) : true))
    .slice()
    .sort((a, b) => a.name.localeCompare(b.name))
})

function spaceName(s: Stack): string {
  return spaces.byId(s.space_id)?.name ?? s.space_slug
}

async function refresh(silent = true): Promise<void> {
  try {
    await stacks.fetchAll(undefined, silent)
  } catch (e) {
    if (!silent) toasts.error('Не удалось загрузить стеки', errorMessage(e))
  }
}

onMounted(async () => {
  await refresh(false)
  try {
    await spaces.fetchAll(true)
  } catch (e) {
    toasts.error('Не удалось загрузить пространства', errorMessage(e))
  }
  try {
    nodes.value = (await api.nodes.list()) ?? []
  } catch {
    // кластер может быть не настроен — тогда просто прячем массовый перенос
    nodes.value = []
  }
})

usePolling(() => refresh(true), 5000, false)

async function act(stack: Stack, action: StackAction): Promise<void> {
  await run(stack.id, action)
}

async function removeStack(stack: Stack): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить стек «${stack.name}»?`,
    text: 'Конфигурация стека будет удалена из Dockster.',
    danger: true,
    confirmLabel: 'Удалить',
    checkbox: {
      label: 'Удалить контейнеры и тома (purge)',
      hint: 'Будет выполнен docker compose down -v.',
    },
  })
  if (!res.ok) return
  removingId.value = stack.id
  try {
    await stacks.remove(stack.id, res.checked)
    toasts.success('Стек удалён', stack.name)
  } catch (e) {
    toasts.error('Не удалось удалить стек', errorMessage(e))
  } finally {
    removingId.value = null
  }
}

// --- массовый перенос стеков на другой узел ---

const nodes = ref<ClusterNode[]>([])
const selected = ref<Set<number>>(new Set())
/** -1 — узел ещё не выбран; 0 — локальный, он же мастер. */
const targetNode = ref<number>(-1)
const planOpen = ref(false)
const plan = ref<MigrationPlan | null>(null)
const planning = ref(false)
const starting = ref(false)

/** Запущенный перенос: план с деплоями и то, на каком шаге он сейчас. */
const runPlan = ref<MigrationPlan | null>(null)
const runIndex = ref(0)
const runResults = ref<Record<number, DeploymentStatus>>({})

// Выбирать узел есть смысл только там, где машин больше одной
const clustered = computed(() => nodes.value.length > 1)

/** Стек живёт на локальном узле как node_id = 0, поэтому у местного узла значение 0. */
function nodeValue(n: ClusterNode): number {
  return n.local ? 0 : n.id
}

const selectedStacks = computed(() => stacks.items.filter((s) => selected.value.has(s.id)))
const movable = computed(() =>
  targetNode.value < 0 ? [] : selectedStacks.value.filter((s) => s.node_id !== targetNode.value),
)
const canMigrate = computed(() => targetNode.value >= 0 && movable.value.length > 0)

const allChecked = computed(
  () => filtered.value.length > 0 && filtered.value.every((s) => selected.value.has(s.id)),
)
const someChecked = computed(
  () => !allChecked.value && filtered.value.some((s) => selected.value.has(s.id)),
)

function toggle(id: number, on: boolean): void {
  const next = new Set(selected.value)
  if (on) next.add(id)
  else next.delete(id)
  selected.value = next
}

/** Чекбокс в шапке трогает только то, что сейчас видно после фильтров. */
function toggleAll(on: boolean): void {
  const next = new Set(selected.value)
  for (const s of filtered.value) {
    if (on) next.add(s.id)
    else next.delete(s.id)
  }
  selected.value = next
}

function clearSelection(): void {
  selected.value = new Set()
}

async function openPlan(): Promise<void> {
  if (!canMigrate.value) return
  planning.value = true
  try {
    plan.value = await api.stacks.migrationPlan(
      selectedStacks.value.map((s) => s.id),
      targetNode.value,
    )
    planOpen.value = true
  } catch (e) {
    toasts.error('Не удалось построить план переноса', errorMessage(e))
  } finally {
    planning.value = false
  }
}

async function startMigration(): Promise<void> {
  if (!canMigrate.value) return
  starting.value = true
  try {
    const res = await api.stacks.migrateMany(
      selectedStacks.value.map((s) => s.id),
      targetNode.value,
    )
    planOpen.value = false
    plan.value = null
    clearSelection()
    runPlan.value = res
    runIndex.value = 0
    runResults.value = {}
    deploymentId.value = res.steps[0]?.deployment_id ?? null
    await refresh(true)
  } catch (e) {
    toasts.error('Не удалось запустить перенос', errorMessage(e))
  } finally {
    starting.value = false
  }
}

/**
 * Деплои всех шагов создаются сразу, а выполняются подряд, поэтому по концу
 * текущего шага просто переключаем лог на следующий.
 */
function onDeploymentFinished(status: DeploymentStatus): void {
  void refresh(true)
  const p = runPlan.value
  if (!p || deploymentId.value === null) return
  const i = p.steps.findIndex((s) => s.deployment_id === deploymentId.value)
  if (i < 0) return
  runResults.value = { ...runResults.value, [p.steps[i].stack_id]: status }
  const next = p.steps[i + 1]
  if (next?.deployment_id) {
    runIndex.value = i + 1
    deploymentId.value = next.deployment_id
  } else {
    runIndex.value = p.steps.length
  }
}

const RUN_LABELS: Record<string, string> = {
  done: 'готово',
  failed: 'ошибка',
  running: 'идёт',
  wait: 'ждёт',
}

function stepState(i: number): 'done' | 'failed' | 'running' | 'wait' {
  const step = runPlan.value?.steps[i]
  const res = step ? runResults.value[step.stack_id] : undefined
  if (res === 'success') return 'done'
  if (res === 'failed') return 'failed'
  return i === runIndex.value ? 'running' : 'wait'
}

function stepColor(state: string): string {
  if (state === 'done') return '#22c55e'
  if (state === 'failed') return '#ef4444'
  if (state === 'running') return 'var(--c-accent)'
  return 'var(--c-text-faint)'
}
</script>

<template>
  <div>
    <PageHeader title="Стеки" subtitle="Все compose-проекты во всех пространствах">
      <template #actions>
        <BaseButton variant="primary" size="sm" @click="modalOpen = true">
          <Plus class="w-4 h-4" />
          Новый стек
        </BaseButton>
      </template>
    </PageHeader>

    <div class="flex flex-wrap items-center gap-2 mb-3">
      <div class="relative flex-1 min-w-48 max-w-sm">
        <Search
          class="w-4 h-4 absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none"
          style="color: var(--c-text-faint)"
        />
        <input v-model="query" class="field pl-8" placeholder="Поиск по имени или проекту" />
      </div>
      <select v-model.number="spaceFilter" class="field w-auto min-w-44">
        <option :value="0">Все пространства</option>
        <option v-for="s in spaces.items" :key="s.id" :value="s.id">{{ s.name }}</option>
      </select>
      <span class="text-xs text-faint">найдено: {{ filtered.length }}</span>
    </div>

    <div
      v-if="clustered && selectedStacks.length"
      class="card p-3 mb-3 flex flex-wrap items-center gap-2"
    >
      <span class="text-sm font-medium">Выбрано: {{ selectedStacks.length }}</span>
      <select v-model.number="targetNode" class="field w-auto min-w-44 text-sm">
        <option :value="-1" disabled>Целевой узел</option>
        <option v-for="n in nodes" :key="n.id" :value="nodeValue(n)">
          {{ n.name }}<template v-if="n.local"> (этот сервер)</template
          ><template v-else-if="n.status !== 'online'"> (не в сети)</template>
        </option>
      </select>
      <BaseButton
        size="sm"
        variant="primary"
        :disabled="!canMigrate"
        :loading="planning"
        @click="openPlan"
      >
        <MoveRight class="w-3.5 h-3.5" />
        Перенести
      </BaseButton>
      <BaseButton size="sm" @click="clearSelection">Снять выделение</BaseButton>
      <span v-if="targetNode < 0" class="text-xs text-faint">выберите целевой узел</span>
      <span v-else-if="!movable.length" class="text-xs text-faint">
        все выбранные стеки уже на этом узле
      </span>
      <span v-else-if="movable.length !== selectedStacks.length" class="text-xs text-faint">
        переедут только {{ movable.length }} — остальные уже там
      </span>
    </div>

    <div v-if="runPlan?.steps.length" class="card p-3 mb-3">
      <div class="flex items-center justify-between gap-2 mb-2">
        <span class="text-sm font-medium">
          Перенос на «{{ runPlan.target_node }}»: шаг
          {{ Math.min(runIndex + 1, runPlan.steps.length) }} из {{ runPlan.steps.length }}
        </span>
        <BaseButton size="xs" variant="ghost" @click="runPlan = null">Скрыть</BaseButton>
      </div>
      <ol class="space-y-1">
        <li
          v-for="(st, i) in runPlan.steps"
          :key="st.stack_id"
          class="flex items-center gap-2 text-xs"
        >
          <span class="font-mono text-faint w-5 shrink-0">{{ st.order }}.</span>
          <button
            class="hover:underline truncate"
            :disabled="!st.deployment_id"
            @click="deploymentId = st.deployment_id ?? null"
          >
            {{ st.stack_name }}
          </button>
          <span class="text-faint truncate">{{ st.from_node }} → {{ runPlan.target_node }}</span>
          <span class="ml-auto shrink-0" :style="{ color: stepColor(stepState(i)) }">
            {{ RUN_LABELS[stepState(i)] }}
          </span>
        </li>
      </ol>
    </div>

    <LoadingBlock v-if="stacks.loading && !stacks.items.length" />

    <div v-else-if="!filtered.length" class="card">
      <EmptyState
        :title="stacks.items.length ? 'Ничего не найдено' : 'Стеков пока нет'"
        :text="
          stacks.items.length
            ? 'Измените фильтр или поисковый запрос.'
            : 'Создайте стек — docker-compose проект внутри пространства.'
        "
        :icon="Layers"
      >
        <BaseButton v-if="!stacks.items.length" variant="primary" size="sm" @click="modalOpen = true">
          <Plus class="w-4 h-4" />
          Новый стек
        </BaseButton>
      </EmptyState>
    </div>

    <div v-else class="card overflow-x-auto">
      <table class="w-full text-sm border-collapse">
        <thead>
          <tr class="text-left text-xs" style="color: var(--c-text-dim)">
            <th v-if="clustered" class="font-medium pl-4 pr-1 py-2 w-8">
              <input
                type="checkbox"
                class="accent-indigo-500 align-middle"
                title="Выбрать все найденные"
                :checked="allChecked"
                :indeterminate.prop="someChecked"
                @change="toggleAll(($event.target as HTMLInputElement).checked)"
              />
            </th>
            <th class="font-medium px-4 py-2">Стек</th>
            <th class="font-medium px-4 py-2">Пространство</th>
            <th class="font-medium px-4 py-2">Статус</th>
            <th class="font-medium px-4 py-2">Контейнеры</th>
            <th class="font-medium px-4 py-2">Сервисы</th>
            <th class="font-medium px-4 py-2">Деплой</th>
            <th class="font-medium px-4 py-2 text-right">Действия</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="s in filtered"
            :key="s.id"
            class="border-t"
            style="border-color: var(--c-border)"
          >
            <td v-if="clustered" class="pl-4 pr-1 py-2.5">
              <input
                type="checkbox"
                class="accent-indigo-500 align-middle"
                :checked="selected.has(s.id)"
                @change="toggle(s.id, ($event.target as HTMLInputElement).checked)"
              />
            </td>
            <td class="px-4 py-2.5">
              <RouterLink :to="`/stacks/${s.id}`" class="font-medium hover:underline">
                {{ s.name }}
              </RouterLink>
              <p class="font-mono text-[11px] text-faint mt-0.5">{{ s.project }}</p>
            </td>
            <td class="px-4 py-2.5">
              <RouterLink
                :to="`/spaces/${s.space_id}`"
                class="text-xs text-dim hover:underline"
              >
                {{ spaceName(s) }}
              </RouterLink>
            </td>
            <td class="px-4 py-2.5"><StatusBadge :status="s.status" size="xs" /></td>
            <td class="px-4 py-2.5 font-mono text-xs text-dim">{{ s.running }}/{{ s.total }}</td>
            <td class="px-4 py-2.5 text-xs text-dim">{{ (s.services ?? []).length }}</td>
            <td class="px-4 py-2.5 text-xs text-dim whitespace-nowrap">
              {{ formatRelative(s.last_deployed_at) }}
            </td>
            <td class="px-4 py-2.5">
              <div class="flex items-center justify-end gap-1.5">
                <BaseButton
                  v-if="isStackUp(s.status)"
                  size="xs"
                  :title="DOWN_HINT"
                  :disabled="busy !== null"
                  @click="act(s, 'down')"
                >
                  <CircleStop class="w-3.5 h-3.5" />
                  Остановить
                </BaseButton>
                <BaseButton
                  v-else
                  size="xs"
                  title="Запустить"
                  :disabled="busy !== null"
                  @click="act(s, 'up')"
                >
                  <Play class="w-3.5 h-3.5" />
                  Запустить
                </BaseButton>
                <BaseButton
                  size="xs"
                  title="Перезапустить"
                  :disabled="busy !== null"
                  @click="act(s, 'restart')"
                >
                  <RotateCw class="w-3.5 h-3.5" />
                  Перезапустить
                </BaseButton>
                <BaseButton
                  size="xs"
                  title="Обновить образы"
                  :disabled="busy !== null"
                  @click="act(s, 'update')"
                >
                  <RefreshCw class="w-3.5 h-3.5" />
                  Обновить
                </BaseButton>
                <BaseButton
                  size="xs"
                  variant="ghost"
                  title="Удалить стек"
                  :loading="removingId === s.id"
                  @click="removeStack(s)"
                >
                  <Trash2 class="w-3.5 h-3.5" style="color: #ef4444" />
                </BaseButton>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <StackFormModal v-model="modalOpen" @saved="refresh(true)" />

    <BaseModal v-model="planOpen" title="Перенос стеков на другой узел" width="40rem">
      <div v-if="plan" class="space-y-3">
        <p class="text-xs text-dim">
          Целевой узел: <span class="font-medium">{{ plan.target_node }}</span
          >. Стеки поедут по очереди, зависимые — после тех, от кого зависят.
        </p>

        <ol v-if="plan.steps.length" class="space-y-1.5">
          <li
            v-for="st in plan.steps"
            :key="st.stack_id"
            class="flex items-start gap-2 text-sm border-t pt-1.5"
            style="border-color: var(--c-border)"
          >
            <span class="font-mono text-xs text-faint mt-0.5 w-5 shrink-0">{{ st.order }}.</span>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-x-2">
                <span class="font-medium">{{ st.stack_name }}</span>
                <span class="text-xs text-faint">{{ st.space_name }}</span>
                <span class="text-xs text-dim">
                  {{ st.from_node }} → {{ plan.target_node }}
                </span>
              </div>
              <p v-if="st.depends_on?.length" class="text-[11px] text-faint mt-0.5">
                после: {{ st.depends_on.join(', ') }}
              </p>
              <p v-if="st.internal_deps" class="text-[11px] text-faint mt-0.5">
                внутри стека есть depends_on
              </p>
            </div>
          </li>
        </ol>
        <p v-else class="text-sm text-dim">Переносить нечего.</p>

        <div
          v-if="plan.warnings.length"
          class="rounded-lg p-3 flex items-start gap-2 text-xs"
          style="background-color: rgba(245, 158, 11, 0.12)"
        >
          <AlertTriangle class="w-4 h-4 shrink-0 mt-0.5" style="color: #f59e0b" />
          <ul class="space-y-1">
            <li v-for="(w, i) in plan.warnings" :key="i">{{ w }}</li>
          </ul>
        </div>

        <div v-if="plan.skipped.length" class="text-xs text-faint">
          <p class="mb-0.5">Пропущены:</p>
          <ul class="space-y-0.5">
            <li v-for="(s, i) in plan.skipped" :key="i">— {{ s }}</li>
          </ul>
        </div>

        <p class="text-xs text-dim">
          Перенос идёт последовательно и с простоем: каждый стек гасится на своём узле, данные
          именованных томов копируются на целевой, после чего стек поднимается там. Тома на
          исходном узле останутся нетронутыми как резервная копия.
        </p>
      </div>
      <template #footer>
        <BaseButton size="sm" @click="planOpen = false">Отмена</BaseButton>
        <BaseButton
          size="sm"
          variant="primary"
          :loading="starting"
          :disabled="!plan?.steps.length"
          @click="startMigration"
        >
          Перенести {{ plan?.steps.length ?? 0 }} стеков
        </BaseButton>
      </template>
    </BaseModal>

    <DeploymentPanel
      :deployment-id="deploymentId"
      @close="closePanel"
      @finished="onDeploymentFinished"
    />
  </div>
</template>
