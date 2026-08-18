<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { Boxes, Layers, Network, Plus } from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import KeyValueEditor from '@/components/ui/KeyValueEditor.vue'
import MultiSelect from '@/components/ui/MultiSelect.vue'
import { api, errorMessage } from '@/api'
import type { EnvVar, Space } from '@/api/types'
import { useSpacesStore } from '@/stores/spaces'
import { useSystemStore } from '@/stores/system'
import { useToastStore } from '@/stores/toasts'
import { usePolling } from '@/composables/usePolling'

const spaces = useSpacesStore()
const toasts = useToastStore()
const system = useSystemStore()

/** Имя общей сети берём из настроек — его же предлагает галочка в форме. */
const sharedNetwork = computed(() => system.settings?.shared_network ?? '')

// Опции сетей для MultiSelect — подтягиваем при открытии модалки
const networkOptions = ref<{ value: string; label: string }[]>([])

const modalOpen = ref(false)
const saving = ref(false)
const formError = ref('')
const name = ref('')
const description = ref('')
const env = ref<EnvVar[]>([])
const networks = ref<string[]>([])
const attachNetworks = ref(true)
const createNetwork = ref(true)
/** Общая сеть кластера удобна, но пространство может жить и на своих сетях. */
const attachShared = ref(true)

/** Предполагаемый slug — им будет названа автоматически созданная сеть. */
const slugPreview = computed(() =>
  name.value
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, ''),
)

/** Агрегированный статус пространства по числу поднятых контейнеров. */
function spaceStatus(s: Space): string {
  const total = s.total ?? 0
  const running = s.running ?? 0
  if (total === 0) return 'stopped'
  if (running >= total) return 'running'
  if (running > 0) return 'partial'
  return 'stopped'
}

async function loadNetworks(): Promise<void> {
  try {
    const list = (await api.networks.list()) ?? []
    networkOptions.value = list.map((n) => ({ value: n.name, label: n.name }))
  } catch (e) {
    toasts.error('Не удалось получить список сетей', errorMessage(e))
  }
}

function openModal(): void {
  name.value = ''
  description.value = ''
  env.value = []
  networks.value = []
  attachNetworks.value = true
  createNetwork.value = true
  attachShared.value = true
  formError.value = ''
  modalOpen.value = true
  void loadNetworks()
}

async function submit(): Promise<void> {
  if (!name.value.trim()) {
    formError.value = 'Укажите имя пространства'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    const s = await spaces.create({
      name: name.value.trim(),
      description: description.value.trim(),
      env: env.value,
      networks: networks.value,
      attach_networks: attachNetworks.value,
      create_network: createNetwork.value,
      attach_shared: attachShared.value,
    })
    toasts.success('Пространство создано', s.name)
    modalOpen.value = false
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  try {
    await spaces.fetchAll()
  } catch (e) {
    toasts.error('Не удалось загрузить пространства', errorMessage(e))
  }
  // Настройки нужны только ради имени общей сети в форме — молча переживём отказ.
  if (!system.settings) await system.fetchSettings().catch(() => undefined)
})

usePolling(() => spaces.fetchAll(true), 5000, false)
</script>

<template>
  <div>
    <PageHeader title="Пространства" subtitle="Логические группы стеков с общими сетями и env">
      <template #actions>
        <BaseButton variant="primary" size="sm" @click="openModal">
          <Plus class="w-4 h-4" />
          Новое пространство
        </BaseButton>
      </template>
    </PageHeader>

    <LoadingBlock v-if="spaces.loading && !spaces.items.length" />

    <div v-else-if="!spaces.items.length" class="card">
      <EmptyState
        title="Пространств пока нет"
        text="Пространство объединяет стеки: общие переменные окружения, общие docker-сети и единый префикс проектов."
        :icon="Boxes"
      >
        <BaseButton variant="primary" size="sm" @click="openModal">
          <Plus class="w-4 h-4" />
          Создать пространство
        </BaseButton>
      </EmptyState>
    </div>

    <div v-else class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3">
      <RouterLink
        v-for="s in spaces.items"
        :key="s.id"
        :to="`/spaces/${s.id}`"
        class="card space-card p-4 flex flex-col gap-3 transition-colors"
      >
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <h2 class="text-sm font-semibold truncate">{{ s.name }}</h2>
            <p class="font-mono text-[11px] text-faint truncate mt-0.5">{{ s.slug }}</p>
          </div>
          <StatusBadge :status="spaceStatus(s)" size="xs" />
        </div>

        <p v-if="s.description" class="text-xs text-dim line-clamp-2">{{ s.description }}</p>

        <div class="flex items-center gap-4 text-xs text-dim mt-auto pt-1">
          <span class="inline-flex items-center gap-1.5">
            <Layers class="w-3.5 h-3.5" style="color: var(--c-text-faint)" />
            {{ s.stacks_count ?? 0 }} стеков
          </span>
          <span class="font-mono">{{ s.running ?? 0 }}/{{ s.total ?? 0 }} контейнеров</span>
        </div>

        <div v-if="(s.networks ?? []).length" class="flex flex-wrap items-center gap-1">
          <Network class="w-3.5 h-3.5 shrink-0" style="color: var(--c-text-faint)" />
          <span
            v-for="n in s.networks ?? []"
            :key="n"
            class="font-mono text-[10px] px-1.5 py-0.5 rounded"
            style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
          >
            {{ n }}
          </span>
        </div>
      </RouterLink>
    </div>

    <BaseModal v-model="modalOpen" title="Новое пространство" width="34rem">
      <div class="space-y-4">
        <div>
          <label class="label">Имя</label>
          <input v-model="name" class="field" placeholder="Production" />
          <p v-if="slugPreview" class="text-[11px] text-faint mt-1 font-mono">
            slug: {{ slugPreview }}
          </p>
        </div>

        <div>
          <label class="label">Описание</label>
          <input v-model="description" class="field" placeholder="Боевое окружение" />
        </div>

        <div>
          <label class="label">Переменные окружения</label>
          <KeyValueEditor v-model="env" />
        </div>

        <div>
          <label class="label">Сети</label>
          <MultiSelect
            v-model="networks"
            :options="networkOptions"
            allow-custom
            placeholder="Выберите docker-сети"
          />
        </div>

        <label class="flex items-center gap-2 text-sm cursor-pointer">
          <input v-model="attachNetworks" type="checkbox" class="accent-indigo-500" />
          Подключать сервисы стеков к этим сетям
        </label>

        <label class="flex items-center gap-2 text-sm cursor-pointer">
          <input v-model="createNetwork" type="checkbox" class="accent-indigo-500" />
          Создать сеть
          <code class="font-mono text-xs text-dim">dockster_{{ slugPreview || 'slug' }}</code>
        </label>

        <label class="flex items-center gap-2 text-sm cursor-pointer">
          <input v-model="attachShared" type="checkbox" class="accent-indigo-500" />
          Подключить общую сеть кластера
          <code class="font-mono text-xs text-dim">{{ sharedNetwork || 'не задана' }}</code>
        </label>

        <p v-if="formError" class="text-xs" style="color: #f87171">{{ formError }}</p>
      </div>

      <template #footer>
        <BaseButton size="sm" @click="modalOpen = false">Отмена</BaseButton>
        <BaseButton size="sm" variant="primary" :loading="saving" @click="submit">
          Создать
        </BaseButton>
      </template>
    </BaseModal>
  </div>
</template>

<style scoped>
.space-card {
  color: inherit;
  text-decoration: none;
}
.space-card:hover {
  border-color: var(--c-border-strong);
}
</style>
