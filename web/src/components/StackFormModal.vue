<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronRight, Network } from 'lucide-vue-next'
import BaseModal from './ui/BaseModal.vue'
import BaseButton from './ui/BaseButton.vue'
import KeyValueEditor from './ui/KeyValueEditor.vue'
import { api, errorMessage } from '@/api'
import { useStacksStore } from '@/stores/stacks'
import { useSpacesStore } from '@/stores/spaces'
import { useToastStore } from '@/stores/toasts'
import type { ClusterNode, EnvVar, Stack } from '@/api/types'

const props = defineProps<{
  modelValue: boolean
  /** Предвыбранное пространство. */
  spaceId?: number
  /** Если задан — режим редактирования. */
  stack?: Stack | null
}>()

const emit = defineEmits<{
  'update:modelValue': [boolean]
  saved: [Stack]
}>()

const router = useRouter()
const stacks = useStacksStore()
const spaces = useSpacesStore()
const toasts = useToastStore()

const name = ref('')
const spaceId = ref<number>(0)
const env = ref<EnvVar[]>([])
const envOpen = ref(false)
const saving = ref(false)
const error = ref('')

const nodes = ref<ClusterNode[]>([])
const nodeId = ref<number>(0)

const isEdit = computed(() => !!props.stack)

// Выбор узла имеет смысл только в кластере из нескольких машин
const showNodes = computed(() => nodes.value.length > 1)

/** Пространство, в которое попадёт стек — из него наследуются сети. */
const selectedSpace = computed(() => spaces.byId(spaceId.value) ?? null)
const spaceNetworks = computed(() => selectedSpace.value?.networks ?? [])
const attachNetworks = computed(() => selectedSpace.value?.attach_networks ?? false)

/** id узла по умолчанию: локальный, если он известен, иначе 0. */
function defaultNodeId(): number {
  return nodes.value.find((n) => n.local)?.id ?? 0
}

async function loadNodes(): Promise<void> {
  try {
    nodes.value = (await api.nodes.list()) ?? []
  } catch {
    // кластер может быть не настроен — тогда просто прячем выбор узла
    nodes.value = []
  }
}

watch(
  () => props.modelValue,
  async (open) => {
    if (!open) return
    error.value = ''
    if (props.stack) {
      name.value = props.stack.name
      spaceId.value = props.stack.space_id
      env.value = (props.stack.env ?? []).map((e) => ({ ...e }))
      nodeId.value = props.stack.node_id ?? 0
      envOpen.value = env.value.length > 0
    } else {
      name.value = ''
      spaceId.value = props.spaceId ?? spaces.items[0]?.id ?? 0
      env.value = []
      nodeId.value = 0
      envOpen.value = false
    }
    await loadNodes()
    if (!nodeId.value) nodeId.value = defaultNodeId()
    if (!spaces.items.length) {
      try {
        await spaces.fetchAll(true)
        if (!spaceId.value) spaceId.value = spaces.items[0]?.id ?? 0
      } catch {
        /* показывать ошибку тут не нужно */
      }
    }
  },
  { immediate: true },
)

async function save(): Promise<void> {
  if (!name.value.trim()) {
    error.value = 'Укажите имя стека'
    return
  }
  if (!spaceId.value) {
    error.value = 'Выберите пространство'
    return
  }
  saving.value = true
  error.value = ''
  try {
    if (props.stack) {
      const s = await stacks.update(props.stack.id, {
        name: name.value.trim(),
        env: env.value,
        node_id: nodeId.value,
      })
      toasts.success('Стек сохранён', s.name)
      emit('saved', s)
      emit('update:modelValue', false)
      return
    }

    // compose не передаём: бэкенд подставит рабочую заготовку,
    // а пользователь допишет её сразу на вкладке «Compose».
    const s = await stacks.create({
      space_id: spaceId.value,
      name: name.value.trim(),
      env: env.value,
      auto_update: false,
      node_id: nodeId.value,
    })
    toasts.success('Стек создан', `${s.name} — допишите compose и запустите`)
    emit('saved', s)
    emit('update:modelValue', false)
    void router.push({ path: `/stacks/${s.id}`, query: { tab: 'compose' } })
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseModal
    :model-value="modelValue"
    :title="isEdit ? 'Редактирование стека' : 'Новый стек'"
    width="36rem"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div class="space-y-4">
      <div class="grid grid-cols-1 gap-3" :class="isEdit ? '' : 'sm:grid-cols-2'">
        <div>
          <label class="label">Название</label>
          <input v-model="name" class="field" placeholder="Web app" />
        </div>
        <div v-if="!isEdit">
          <label class="label">Пространство</label>
          <select v-model.number="spaceId" class="field">
            <option v-for="s in spaces.items" :key="s.id" :value="s.id">{{ s.name }}</option>
          </select>
        </div>
      </div>

      <div v-if="showNodes" class="sm:max-w-[calc(50%-0.375rem)]">
        <label class="label">Узел</label>
        <select v-model.number="nodeId" class="field">
          <option v-for="n in nodes" :key="n.id" :value="n.id">
            {{ n.name }}{{ n.local ? ' (этот сервер)' : '' }}
          </option>
        </select>
      </div>

      <!-- Сети наследуются от пространства и правятся только в его настройках -->
      <div v-if="!isEdit">
        <label class="label">Сети</label>
        <div
          class="rounded-lg border px-3 py-2.5"
          style="border-color: var(--c-border); background-color: var(--c-surface-2)"
        >
          <template v-if="!attachNetworks">
            <p class="text-xs text-dim">
              Автоматическое подключение к сетям выключено в настройках пространства — стек
              останется в собственной сети compose-проекта.
            </p>
          </template>
          <template v-else-if="spaceNetworks.length">
            <div class="flex flex-wrap items-center gap-1.5">
              <span
                v-for="n in spaceNetworks"
                :key="n"
                class="inline-flex items-center gap-1 text-[11px] font-mono px-1.5 py-0.5 rounded"
                style="background-color: var(--c-accent-soft); color: var(--c-accent)"
              >
                <Network class="w-3 h-3" />
                {{ n }}
              </span>
            </div>
            <p class="text-[11px] text-faint mt-1.5">
              Наследуются от пространства — изменить можно в его настройках.
            </p>
          </template>
          <template v-else>
            <p class="text-xs text-dim">
              У пространства нет сетей. Добавьте их на вкладке «Сети» в настройках пространства.
            </p>
          </template>
        </div>
      </div>

      <!-- Переменные окружения — необязательный сворачиваемый блок -->
      <div>
        <button
          type="button"
          class="flex items-center gap-1.5 text-sm font-medium"
          @click="envOpen = !envOpen"
        >
          <ChevronRight
            class="w-3.5 h-3.5 transition-transform"
            :class="envOpen ? 'rotate-90' : ''"
            style="color: var(--c-text-dim)"
          />
          Переменные окружения
          <span class="text-[11px] font-normal text-faint">
            {{ env.length ? `— ${env.length}` : '— необязательно' }}
          </span>
        </button>
        <div v-if="envOpen" class="mt-2">
          <KeyValueEditor v-model="env" />
        </div>
      </div>

      <p v-if="!isEdit" class="text-[11px] text-faint">
        После создания откроется вкладка «Compose» с рабочей заготовкой — там опишите сервисы.
      </p>

      <p v-if="error" class="text-xs" style="color: #f87171">{{ error }}</p>
    </div>

    <template #footer>
      <BaseButton size="sm" @click="emit('update:modelValue', false)">Отмена</BaseButton>
      <BaseButton size="sm" variant="primary" :loading="saving" @click="save">
        {{ isEdit ? 'Сохранить' : 'Создать' }}
      </BaseButton>
    </template>
  </BaseModal>
</template>
