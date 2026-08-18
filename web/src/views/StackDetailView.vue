<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { CircleAlert, Layers, MoveRight, Trash2 } from 'lucide-vue-next'
import DeploymentPanel from '@/components/DeploymentPanel.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import TabsNav from '@/components/ui/TabsNav.vue'
import OverviewTab from './stack/OverviewTab.vue'
import ComposeTab from './stack/ComposeTab.vue'
import ServicesEditorTab from './stack/ServicesEditorTab.vue'
import EnvTab from './stack/EnvTab.vue'
import ContainersTab from './stack/ContainersTab.vue'
import DomainsTab from './stack/DomainsTab.vue'
import HistoryTab from './stack/HistoryTab.vue'
import { api, errorMessage } from '@/api'
import type { ClusterNode, Stack, StackAction } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { useStackActions } from '@/composables/useStackActions'
import { useConfirmStore } from '@/stores/confirm'
import { useStacksStore } from '@/stores/stacks'
import { useToastStore } from '@/stores/toasts'
import { formatRelative } from '@/utils/format'

const props = defineProps<{ id: string }>()

const route = useRoute()
const router = useRouter()
const stacks = useStacksStore()
const toasts = useToastStore()
const confirm = useConfirmStore()
const { deploymentId, busy, run, rollingService, closePanel } = useStackActions()

const stackId = computed(() => Number(props.id))

const stack = ref<Stack | null>(null)
const loading = ref(true)
const loadError = ref('')
const saving = ref(false)

/** Рабочая копия compose — общая для текстового и GUI-редактора. */
const composeDraft = ref('')
const dirty = computed(() => !!stack.value && composeDraft.value !== stack.value.compose)

const TABS = [
  { key: 'overview', label: 'Обзор' },
  { key: 'compose', label: 'Compose' },
  { key: 'services', label: 'Редактор сервисов' },
  { key: 'env', label: 'Переменные' },
  { key: 'containers', label: 'Контейнеры' },
  { key: 'domains', label: 'Домены' },
  { key: 'history', label: 'История' },
]

function tabFromQuery(v: unknown): string {
  return typeof v === 'string' && TABS.some((t) => t.key === v) ? v : 'overview'
}

const tab = ref(tabFromQuery(route.query.tab))

watch(tab, (t) => {
  if (route.query.tab === t) return
  void router.replace({ query: { ...route.query, tab: t } })
})

watch(
  () => route.query.tab,
  (q) => {
    const t = tabFromQuery(q)
    if (t !== tab.value) tab.value = t
  },
)

async function load(silent = false): Promise<void> {
  if (!silent) loading.value = true
  try {
    const wasDirty = dirty.value
    const s = await api.stacks.get(stackId.value)
    stack.value = s
    loadError.value = ''
    // черновик не затираем, если пользователь его правил
    if (!wasDirty) composeDraft.value = s.compose
  } catch (e) {
    if (!silent) {
      loadError.value = errorMessage(e)
      toasts.error('Не удалось загрузить стек', loadError.value)
    }
  } finally {
    if (!silent) loading.value = false
  }
}

void load()
usePolling(() => load(true), 5000, false)

watch(stackId, () => {
  stack.value = null
  composeDraft.value = ''
  void load()
})

function refresh(): void {
  void load(true)
}

async function saveCompose(): Promise<void> {
  if (!stack.value) return
  saving.value = true
  try {
    stack.value = await stacks.update(stack.value.id, { compose: composeDraft.value })
    composeDraft.value = stack.value.compose
    toasts.success('Compose сохранён')
    await load(true)
  } catch (e) {
    toasts.error('Не удалось сохранить compose', errorMessage(e))
  } finally {
    saving.value = false
  }
}

async function onAction(action: StackAction): Promise<void> {
  await run(stackId.value, action)
}

async function onRolling(service: string): Promise<void> {
  await rollingService(stackId.value, service)
}

/** Показать живой лог уже запущенного деплоя из истории. */
function openDeployment(id: number): void {
  deploymentId.value = id
}

// --- перенос стека на другой узел ---

const migrateOpen = ref(false)
const migrateTarget = ref<number>(0)
const migrating = ref(false)
const migrateNodes = ref<ClusterNode[]>([])

async function openMigrate(): Promise<void> {
  migrateOpen.value = true
  try {
    migrateNodes.value = await api.nodes.list()
    const other = migrateNodes.value.find((n) => n.id !== stack.value?.node_id)
    migrateTarget.value = other?.id ?? 0
  } catch (e) {
    toasts.error('Не удалось получить список узлов', errorMessage(e))
  }
}

async function migrate(): Promise<void> {
  if (!stack.value) return
  const target = migrateNodes.value.find((n) => n.id === migrateTarget.value)
  const res = await confirm.ask({
    title: `Перенести стек на «${target?.name ?? 'узел'}»?`,
    text:
      'Стек будет остановлен на текущем узле, данные именованных томов скопированы ' +
      'на целевой, после чего стек поднимется там. Тома на исходном узле останутся ' +
      'нетронутыми как резервная копия.',
    confirmLabel: 'Перенести',
  })
  if (!res.ok) return
  migrating.value = true
  try {
    const { deployment_id } = await api.stacks.migrate(stack.value.id, migrateTarget.value)
    migrateOpen.value = false
    deploymentId.value = deployment_id
  } catch (e) {
    toasts.error('Не удалось запустить перенос', errorMessage(e))
  } finally {
    migrating.value = false
  }
}

async function removeStack(): Promise<void> {
  const res = await confirm.ask({
    title: 'Удалить стек?',
    text: 'Контейнеры стека будут остановлены и удалены, запись о стеке — стёрта.',
    danger: true,
    confirmLabel: 'Удалить',
    checkbox: { label: 'Удалить тома (down -v / purge)' },
  })
  if (!res.ok) return
  try {
    await stacks.remove(stackId.value, res.checked)
    toasts.success('Стек удалён')
    void router.push('/stacks')
  } catch (e) {
    toasts.error('Не удалось удалить стек', errorMessage(e))
  }
}
</script>

<template>
  <div>
    <LoadingBlock v-if="loading && !stack" />

    <EmptyState
      v-else-if="!stack"
      title="Стек не найден"
      :text="loadError || 'Возможно, он был удалён.'"
      :icon="CircleAlert"
    >
      <BaseButton size="sm" @click="router.push('/stacks')">К списку стеков</BaseButton>
    </EmptyState>

    <template v-else>
      <PageHeader :title="stack.name">
        <template #badge>
          <StatusBadge :status="stack.status" />
          <span
            v-if="dirty"
            class="inline-flex items-center gap-1 text-[11px] px-1.5 py-0.5 rounded"
            style="background: rgba(234, 179, 8, 0.14); color: #eab308"
          >
            <CircleAlert class="w-3 h-3" />
            есть несохранённые изменения
          </span>
        </template>

        <template #meta>
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-dim mt-1.5">
            <RouterLink
              :to="`/spaces/${stack.space_id}`"
              class="inline-flex items-center gap-1 hover:underline"
            >
              <Layers class="w-3.5 h-3.5" />
              {{ stack.space_slug }}
            </RouterLink>
            <span class="font-mono">{{ stack.project }}</span>
            <span>{{ stack.running }}/{{ stack.total }} контейнеров</span>
            <span>деплой: {{ formatRelative(stack.last_deployed_at) }}</span>
          </div>
        </template>

        <template #actions>
          <BaseButton size="sm" @click="openMigrate">
            <MoveRight class="w-3.5 h-3.5" />
            Перенести на узел
          </BaseButton>
          <BaseButton size="sm" variant="danger" @click="removeStack">
            <Trash2 class="w-3.5 h-3.5" />
            Удалить стек
          </BaseButton>
        </template>
      </PageHeader>

      <TabsNav v-model="tab" :tabs="TABS" />

      <div class="mt-4">
        <OverviewTab
          v-if="tab === 'overview'"
          :stack="stack"
          :busy="busy"
          @action="onAction"
          @rolling="onRolling"
        />

        <ComposeTab
          v-else-if="tab === 'compose'"
          v-model="composeDraft"
          :stack-id="stack.id"
          :saving="saving"
          @save="saveCompose"
        />

        <ServicesEditorTab
          v-else-if="tab === 'services'"
          v-model="composeDraft"
          :saving="saving"
          :stack-id="stack.id"
          :stack-slug="stack.slug"
          @save="saveCompose"
        />

        <EnvTab v-else-if="tab === 'env'" :stack="stack" @saved="refresh" />

        <ContainersTab v-else-if="tab === 'containers'" :stack-id="stack.id" />

        <DomainsTab v-else-if="tab === 'domains'" :stack="stack" />

        <HistoryTab
          v-else-if="tab === 'history'"
          :stack-id="stack.id"
          @open="openDeployment"
        />
      </div>
    </template>

    <DeploymentPanel
      :deployment-id="deploymentId"
      @close="closePanel"
      @finished="refresh"
    />

    <BaseModal v-model="migrateOpen" title="Перенос стека на другой узел">
      <div class="space-y-3">
        <div>
          <label class="label">Целевой узел</label>
          <select v-model.number="migrateTarget" class="field text-sm">
            <option
              v-for="n in migrateNodes.filter((x) => x.id !== stack?.node_id)"
              :key="n.id"
              :value="n.id"
            >
              {{ n.name }}<template v-if="n.status !== 'online'"> (не в сети)</template>
            </option>
          </select>
        </div>
        <p class="text-xs text-dim">
          Перенос идёт с простоем: стек гасится на текущем узле, данные именованных томов
          копируются потоком на целевой, затем стек поднимается там. Внешние тома
          (<span class="font-mono">external</span>) и bind-каталоги не переносятся.
        </p>
      </div>
      <template #footer>
        <BaseButton size="sm" @click="migrateOpen = false">Отмена</BaseButton>
        <BaseButton
          size="sm"
          variant="primary"
          :loading="migrating"
          :disabled="!migrateNodes.filter((x) => x.id !== stack?.node_id).length"
          @click="migrate"
        >
          Перенести
        </BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
