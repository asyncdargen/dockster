<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import {
  ArrowLeft,
  CircleStop,
  Layers,
  Play,
  Plus,
  RefreshCw,
  RotateCw,
  Save,
  Trash2,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import TabsNav from '@/components/ui/TabsNav.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import KeyValueEditor from '@/components/ui/KeyValueEditor.vue'
import MultiSelect from '@/components/ui/MultiSelect.vue'
import StackFormModal from '@/components/StackFormModal.vue'
import DeploymentPanel from '@/components/DeploymentPanel.vue'
import { api, ApiError, errorMessage } from '@/api'
import type { EnvVar, Space, Stack } from '@/api/types'
import { useStacksStore } from '@/stores/stacks'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { usePolling } from '@/composables/usePolling'
import { DOWN_HINT, isStackUp, useStackActions } from '@/composables/useStackActions'
import { formatRelative } from '@/utils/format'

const props = defineProps<{ id: string }>()

const router = useRouter()
const stacksStore = useStacksStore()
const toasts = useToastStore()
const confirm = useConfirmStore()
const { deploymentId, busy, run, closePanel } = useStackActions()

const spaceId = computed(() => Number(props.id))
const space = ref<Space | null>(null)
const loading = ref(true)
const tab = ref('stacks')

// Формы вкладок
const envDraft = ref<EnvVar[]>([])
const networksDraft = ref<string[]>([])
const attachDraft = ref(true)
const nameDraft = ref('')
const descDraft = ref('')
const savingEnv = ref(false)
const savingNetworks = ref(false)
const savingSettings = ref(false)
const removing = ref(false)

const networkOptions = ref<{ value: string; label: string }[]>([])
const stackModal = ref(false)

const stacks = computed(() =>
  stacksStore.items
    .filter((s) => s.space_id === spaceId.value)
    .slice()
    .sort((a, b) => a.name.localeCompare(b.name)),
)

/** Агрегированный статус по контейнерам пространства. */
const aggregateStatus = computed(() => {
  const total = stacks.value.reduce((n, s) => n + s.total, 0)
  const running = stacks.value.reduce((n, s) => n + s.running, 0)
  if (total === 0) return 'stopped'
  if (running >= total) return 'running'
  if (running > 0) return 'partial'
  return 'stopped'
})

const tabs = computed(() => [
  { key: 'stacks', label: 'Стеки', badge: stacks.value.length },
  { key: 'env', label: 'Переменные окружения', badge: (space.value?.env ?? []).length },
  { key: 'networks', label: 'Сети', badge: (space.value?.networks ?? []).length },
  { key: 'settings', label: 'Настройки' },
])

/** Заполняет черновики форм из загруженного пространства. */
function resetDrafts(s: Space): void {
  envDraft.value = (s.env ?? []).map((e) => ({ ...e }))
  networksDraft.value = [...(s.networks ?? [])]
  attachDraft.value = s.attach_networks
  nameDraft.value = s.name
  descDraft.value = s.description
}

async function loadSpace(): Promise<void> {
  loading.value = true
  try {
    const s = await api.spaces.get(spaceId.value)
    space.value = s
    resetDrafts(s)
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) {
      toasts.error('Пространство не найдено', `id=${props.id}`)
      void router.replace('/spaces')
      return
    }
    toasts.error('Не удалось загрузить пространство', errorMessage(e))
  } finally {
    loading.value = false
  }
}

async function loadNetworks(): Promise<void> {
  try {
    const list = (await api.networks.list()) ?? []
    networkOptions.value = list.map((n) => ({ value: n.name, label: n.name }))
  } catch (e) {
    toasts.error('Не удалось получить список сетей', errorMessage(e))
  }
}

async function refreshStacks(silent = true): Promise<void> {
  try {
    await stacksStore.fetchAll(spaceId.value, silent)
  } catch (e) {
    if (!silent) toasts.error('Не удалось загрузить стеки', errorMessage(e))
  }
}

watch(
  spaceId,
  () => {
    void loadSpace()
    void refreshStacks(false)
  },
  { immediate: true },
)

watch(tab, (t) => {
  if (t === 'networks' && !networkOptions.value.length) void loadNetworks()
})

usePolling(() => refreshStacks(true), 5000, false)

async function saveEnv(): Promise<void> {
  savingEnv.value = true
  try {
    space.value = await api.spaces.update(spaceId.value, { env: envDraft.value })
    toasts.success('Переменные сохранены')
  } catch (e) {
    toasts.error('Не удалось сохранить переменные', errorMessage(e))
  } finally {
    savingEnv.value = false
  }
}

async function saveNetworks(): Promise<void> {
  savingNetworks.value = true
  try {
    space.value = await api.spaces.update(spaceId.value, {
      networks: networksDraft.value,
      attach_networks: attachDraft.value,
    })
    toasts.success('Сети сохранены')
  } catch (e) {
    toasts.error('Не удалось сохранить сети', errorMessage(e))
  } finally {
    savingNetworks.value = false
  }
}

async function saveSettings(): Promise<void> {
  if (!nameDraft.value.trim()) {
    toasts.error('Укажите имя пространства')
    return
  }
  savingSettings.value = true
  try {
    space.value = await api.spaces.update(spaceId.value, {
      name: nameDraft.value.trim(),
      description: descDraft.value.trim(),
    })
    toasts.success('Настройки сохранены')
  } catch (e) {
    toasts.error('Не удалось сохранить настройки', errorMessage(e))
  } finally {
    savingSettings.value = false
  }
}

async function removeSpace(): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить пространство «${space.value?.name ?? ''}»?`,
    text: 'Действие необратимо. Настройки пространства будут удалены.',
    danger: true,
    confirmLabel: 'Удалить',
    checkbox: {
      label: 'Удалить стеки и контейнеры (purge)',
      hint: 'Будет выполнен down -v для каждого стека пространства.',
    },
  })
  if (!res.ok) return
  removing.value = true
  try {
    await api.spaces.remove(spaceId.value, res.checked)
    toasts.success('Пространство удалено')
    void router.replace('/spaces')
  } catch (e) {
    toasts.error('Не удалось удалить пространство', errorMessage(e))
  } finally {
    removing.value = false
  }
}

async function runAction(
  stack: Stack,
  action: 'up' | 'down' | 'restart' | 'update',
): Promise<void> {
  await run(stack.id, action)
}

function onStackSaved(): void {
  void refreshStacks(true)
}
</script>

<template>
  <div>
    <LoadingBlock v-if="loading && !space" />

    <template v-else-if="space">
      <PageHeader :title="space.name" :subtitle="space.description || undefined">
        <template #badge>
          <StatusBadge :status="aggregateStatus" size="xs" />
          <span class="font-mono text-xs text-faint">{{ space.slug }}</span>
        </template>
        <template #actions>
          <RouterLink to="/spaces">
            <BaseButton size="sm">
              <ArrowLeft class="w-4 h-4" />
              Назад к пространствам
            </BaseButton>
          </RouterLink>
          <BaseButton variant="primary" size="sm" @click="stackModal = true">
            <Plus class="w-4 h-4" />
            Создать стек
          </BaseButton>
        </template>
      </PageHeader>

      <TabsNav v-model="tab" :tabs="tabs" />

      <!-- Стеки -->
      <div v-if="tab === 'stacks'" class="mt-4">
        <div v-if="!stacks.length" class="card">
          <EmptyState
            title="В пространстве нет стеков"
            text="Стек — это docker-compose проект, разворачиваемый внутри пространства."
            :icon="Layers"
          >
            <BaseButton variant="primary" size="sm" @click="stackModal = true">
              <Plus class="w-4 h-4" />
              Создать стек
            </BaseButton>
          </EmptyState>
        </div>

        <div v-else class="space-y-2">
          <div
            v-for="s in stacks"
            :key="s.id"
            class="card px-4 py-3 flex flex-wrap items-center gap-x-4 gap-y-2"
          >
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <RouterLink
                  :to="`/stacks/${s.id}`"
                  class="text-sm font-medium truncate hover:underline"
                >
                  {{ s.name }}
                </RouterLink>
                <StatusBadge :status="s.status" size="xs" />
              </div>
              <p class="font-mono text-[11px] text-faint truncate mt-0.5">{{ s.project }}</p>
            </div>

            <div class="flex items-center gap-4 text-xs text-dim shrink-0">
              <span class="font-mono">{{ s.running }}/{{ s.total }}</span>
              <span>{{ (s.services ?? []).length }} сервисов</span>
              <span>{{ formatRelative(s.last_deployed_at) }}</span>
            </div>

            <div class="flex items-center gap-1.5 shrink-0">
              <BaseButton
                v-if="isStackUp(s.status)"
                size="xs"
                :title="DOWN_HINT"
                :disabled="busy !== null"
                @click="runAction(s, 'down')"
              >
                <CircleStop class="w-3.5 h-3.5" />
                Остановить
              </BaseButton>
              <BaseButton
                v-else
                size="xs"
                title="Запустить"
                :disabled="busy !== null"
                @click="runAction(s, 'up')"
              >
                <Play class="w-3.5 h-3.5" />
                Запустить
              </BaseButton>
              <BaseButton
                size="xs"
                title="Перезапустить"
                :disabled="busy !== null"
                @click="runAction(s, 'restart')"
              >
                <RotateCw class="w-3.5 h-3.5" />
                Перезапустить
              </BaseButton>
              <BaseButton
                size="xs"
                title="Обновить образы"
                :disabled="busy !== null"
                @click="runAction(s, 'update')"
              >
                <RefreshCw class="w-3.5 h-3.5" />
                Обновить
              </BaseButton>
            </div>
          </div>
        </div>
      </div>

      <!-- Переменные окружения -->
      <BaseCard
        v-else-if="tab === 'env'"
        class="mt-4"
        title="Переменные окружения"
        subtitle="Подставляются во все стеки пространства"
      >
        <KeyValueEditor v-model="envDraft" />
        <div class="mt-4">
          <BaseButton variant="primary" size="sm" :loading="savingEnv" @click="saveEnv">
            <Save class="w-4 h-4" />
            Сохранить
          </BaseButton>
        </div>
      </BaseCard>

      <!-- Сети -->
      <BaseCard
        v-else-if="tab === 'networks'"
        class="mt-4"
        title="Сети"
        subtitle="Docker-сети, доступные стекам пространства"
      >
        <div class="space-y-4">
          <div>
            <label class="label">Docker-сети</label>
            <MultiSelect
              v-model="networksDraft"
              :options="networkOptions"
              allow-custom
              placeholder="Выберите сети"
            />
          </div>

          <label class="flex items-center gap-2 text-sm cursor-pointer">
            <input v-model="attachDraft" type="checkbox" class="accent-indigo-500" />
            Автоматически подключать сервисы стеков к этим сетям
          </label>

          <BaseButton variant="primary" size="sm" :loading="savingNetworks" @click="saveNetworks">
            <Save class="w-4 h-4" />
            Сохранить
          </BaseButton>
        </div>
      </BaseCard>

      <!-- Настройки -->
      <div v-else-if="tab === 'settings'" class="mt-4 space-y-4">
        <BaseCard title="Основные настройки">
          <div class="space-y-3 max-w-lg">
            <div>
              <label class="label">Имя</label>
              <input v-model="nameDraft" class="field" placeholder="Production" />
            </div>
            <div>
              <label class="label">Описание</label>
              <input v-model="descDraft" class="field" placeholder="Боевое окружение" />
            </div>
            <div>
              <label class="label">Slug</label>
              <input class="field font-mono text-xs" :value="space.slug" disabled />
            </div>
            <BaseButton
              variant="primary"
              size="sm"
              :loading="savingSettings"
              @click="saveSettings"
            >
              <Save class="w-4 h-4" />
              Сохранить
            </BaseButton>
          </div>
        </BaseCard>

        <BaseCard title="Опасная зона">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <p class="text-xs text-dim max-w-md">
              Удаление пространства уберёт его настройки. С опцией purge также будут снесены все
              стеки пространства вместе с контейнерами и томами.
            </p>
            <BaseButton variant="danger" size="sm" :loading="removing" @click="removeSpace">
              <Trash2 class="w-4 h-4" />
              Удалить пространство
            </BaseButton>
          </div>
        </BaseCard>
      </div>

      <StackFormModal v-model="stackModal" :space-id="space.id" @saved="onStackSaved" />
    </template>

    <DeploymentPanel
      :deployment-id="deploymentId"
      @close="closePanel"
      @finished="refreshStacks(true)"
    />
  </div>
</template>
