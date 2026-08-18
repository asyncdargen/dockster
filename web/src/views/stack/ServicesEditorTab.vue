<script setup lang="ts">
// GUI-конструктор сервисов: работает поверх того же YAML, что и вкладка Compose.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertTriangle, Boxes, ChevronDown, Plus, Save, Trash2 } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import KeyValueEditor from '@/components/ui/KeyValueEditor.vue'
import MultiSelect from '@/components/ui/MultiSelect.vue'
import ResourcesEditor from '@/views/stack/ResourcesEditor.vue'
import ServiceNetworks from '@/views/stack/ServiceNetworks.vue'
import {
  emptyResources,
  emptyService,
  hasResources,
  parseCompose,
  serviceFromTemplate,
  stringifyCompose,
  undeclaredResources,
} from '@/utils/composeModel'
import type { ComposeDoc, ResourceDef, ServiceModel } from '@/utils/composeModel'
import { SERVICE_TEMPLATE_OPTIONS } from '@/utils/composeTemplates'
import { useConfirmStore } from '@/stores/confirm'
import { api } from '@/api'

const props = defineProps<{
  modelValue: string
  saving?: boolean
  /** Нужен, чтобы подсказать порты уже запущенных контейнеров стека. */
  stackId?: number
  /** Слаг стека — из него Dockster строит алиас сервиса в общих сетях. */
  stackSlug?: string
}>()
const emit = defineEmits<{ 'update:modelValue': [string]; save: [] }>()

const confirm = useConfirmStore()

const doc = ref<ComposeDoc | null>(null)
const parseError = ref('')
const selectedIdx = ref(0)
/** Что редактируем справа: конкретный сервис или ресурсы стека целиком. */
const view = ref<'service' | 'networks' | 'volumes'>('service')

/** Последний YAML, сгенерированный нами — защита от цикла с внешним v-model. */
let lastEmitted = ''
/** true во время применения внешнего YAML: сериализовать обратно не нужно. */
let applying = false

/** Заглушка, чтобы форма всегда имела непустую модель (рендерится только при наличии сервисов). */
const placeholder = emptyService('')
const services = computed<ServiceModel[]>(() => doc.value?.services ?? [])
const sel = computed<ServiceModel>(() => services.value[selectedIdx.value] ?? placeholder)

const RESTART_OPTIONS = ['', 'no', 'always', 'on-failure', 'unless-stopped']

function load(text: string): void {
  const res = parseCompose(text)
  parseError.value = res.error
  if (!res.doc) return
  const prevName = services.value[selectedIdx.value]?.name
  applying = true
  doc.value = res.doc
  const idx = prevName ? res.doc.services.findIndex((s) => s.name === prevName) : -1
  selectedIdx.value = idx >= 0 ? idx : 0
  void nextTick(() => {
    applying = false
  })
}

function sync(): void {
  if (!doc.value) return
  const text = stringifyCompose(doc.value)
  lastEmitted = text
  if (text !== props.modelValue) emit('update:modelValue', text)
}

watch(
  () => props.modelValue,
  (v) => {
    if (v === lastEmitted) return
    load(v)
  },
  { immediate: true },
)

watch(
  doc,
  () => {
    if (applying) return
    sync()
  },
  { deep: true },
)

// --- имя сервиса ---

const nameDraft = ref('')
watch(sel, (s) => (nameDraft.value = s.name), { immediate: true })

const nameError = computed(() => {
  const v = nameDraft.value.trim()
  if (!v) return 'Имя не может быть пустым'
  if (!/^[a-zA-Z0-9._-]+$/.test(v)) return 'Допустимы латиница, цифры, точка, дефис, подчёркивание'
  if (services.value.some((s, i) => i !== selectedIdx.value && s.name === v))
    return 'Сервис с таким именем уже есть'
  return ''
})

watch(nameDraft, () => {
  if (!nameError.value) sel.value.name = nameDraft.value.trim()
})

// --- список сервисов ---

const menuOpen = ref(false)
const menuRoot = ref<HTMLElement | null>(null)
/** Раскрывать список вверх, если под кнопкой не хватает места до низа экрана. */
const dropUp = ref(false)

/** Примерная высота меню: строка ~2rem плюс паддинги контейнера. */
const MENU_HEIGHT = SERVICE_TEMPLATE_OPTIONS.length * 32 + 16

function toggleMenu(): void {
  if (menuOpen.value) {
    menuOpen.value = false
    return
  }
  const rect = menuRoot.value?.getBoundingClientRect()
  dropUp.value = !!rect && window.innerHeight - rect.bottom < MENU_HEIGHT + 16
  menuOpen.value = true
}

function onDocClick(e: MouseEvent): void {
  if (menuRoot.value && !menuRoot.value.contains(e.target as Node)) menuOpen.value = false
}

function onEsc(e: KeyboardEvent): void {
  if (e.key === 'Escape') menuOpen.value = false
}

onMounted(() => {
  document.addEventListener('mousedown', onDocClick)
  document.addEventListener('keydown', onEsc)
})
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocClick)
  document.removeEventListener('keydown', onEsc)
})

function addService(key: string): void {
  menuOpen.value = false
  if (!doc.value) return
  const svc = serviceFromTemplate(
    key,
    services.value.map((s) => s.name),
  )
  doc.value.services.push(svc)
  selectedIdx.value = doc.value.services.length - 1
}

async function removeService(): Promise<void> {
  const d = doc.value
  if (!d || !services.value.length) return
  const name = sel.value.name
  const r = await confirm.ask({
    title: `Удалить сервис ${name}?`,
    text: 'Сервис будет убран из compose-файла. Изменения применятся после сохранения.',
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!r.ok) return
  d.services.splice(selectedIdx.value, 1)
  selectedIdx.value = Math.max(0, Math.min(selectedIdx.value, d.services.length - 1))
}

// --- опции для селектов ---

const dependsOptions = computed(() =>
  services.value
    .filter((_, i) => i !== selectedIdx.value)
    .map((s) => ({ value: s.name, label: s.name })),
)

const networkNames = computed(() => {
  const names = new Set<string>()
  for (const n of doc.value?.networks ?? []) if (n.key) names.add(n.key)
  for (const s of services.value) for (const n of s.networks) if (n.name) names.add(n.name)
  return [...names]
})

// --- ресурсы стека (секции networks/volumes верхнего уровня) ---

const missing = computed(() =>
  doc.value ? undeclaredResources(doc.value) : { volumes: [], networks: [] },
)
const missingCount = computed(() => missing.value.volumes.length + missing.value.networks.length)

/** Ключ ресурса → сервисы, которые на него ссылаются. */
const networkUsage = computed(() => {
  const out: Record<string, string[]> = {}
  for (const s of services.value) {
    for (const n of s.networks) {
      if (!n.name) continue
      ;(out[n.name] ??= []).push(s.name)
    }
  }
  return out
})

const volumeUsage = computed(() => {
  const out: Record<string, string[]> = {}
  for (const s of services.value) {
    for (const v of s.volumes) {
      const src = v.src.trim()
      if (!src || src.startsWith('.') || src.startsWith('/') || src.startsWith('$')) continue
      ;(out[src] ??= []).push(s.name)
    }
  }
  return out
})

function selectService(i: number): void {
  selectedIdx.value = i
  view.value = 'service'
}

const resourceTabs = computed(() => [
  { key: 'networks' as const, label: 'Сети', count: doc.value?.networks.length ?? 0 },
  { key: 'volumes' as const, label: 'Тома', count: doc.value?.volumes.length ?? 0 },
])

function setNetworks(list: ResourceDef[]): void {
  if (doc.value) doc.value.networks = list
}
function setVolumes(list: ResourceDef[]): void {
  if (doc.value) doc.value.volumes = list
}

// Существующие в Docker сети и тома — подсказки при подключении external
const existingNetworks = ref<string[]>([])
const existingVolumes = ref<string[]>([])

onMounted(async () => {
  const [nets, vols] = await Promise.allSettled([api.networks.list(), api.volumes.list()])
  if (nets.status === 'fulfilled') existingNetworks.value = nets.value.map((n) => n.name)
  if (vols.status === 'fulfilled') existingVolumes.value = vols.value.map((v) => v.name)
})

// --- подсказки портов ---

/** Порты, которые объявляет образ, плюс порты уже запущенных контейнеров сервиса. */
const portHints = ref<string[]>([])
const imageCache = new Map<string, string[]>()
const containerPorts = ref<Record<string, string[]>>({})

watch(
  () => props.stackId,
  async (id) => {
    containerPorts.value = {}
    if (!id) return
    try {
      const list = await api.stacks.containers(id)
      const out: Record<string, string[]> = {}
      for (const c of list) {
        if (!c.service) continue
        for (const p of c.ports ?? []) {
          const cp = String(p.container)
          if (cp) (out[c.service] ??= []).push(cp)
        }
      }
      containerPorts.value = out
    } catch {
      containerPorts.value = {}
    }
  },
  { immediate: true },
)

watch(
  [() => sel.value.image, () => sel.value.name, containerPorts],
  async () => {
    const hints = new Set<string>(containerPorts.value[sel.value.name] ?? [])
    const image = sel.value.image.trim()
    if (image) {
      let ports = imageCache.get(image)
      if (!ports) {
        try {
          const info = await api.images.inspect(image)
          // "80/tcp" → "80"
          ports = (info.exposed_ports ?? []).map((p) => p.split('/')[0])
        } catch {
          ports = []
        }
        imageCache.set(image, ports)
      }
      for (const p of ports) hints.add(p)
    }
    portHints.value = [...hints].sort((a, b) => Number(a) - Number(b))
  },
  { immediate: true },
)

// --- имя контейнера ---

/**
 * Пустой container_name = имя генерирует Docker. Тогда контейнер можно пересоздавать
 * рядом со старым, а значит доступно обновление без простоя.
 */
const autoContainerName = computed({
  get: () => !sel.value.container_name.trim(),
  set: (on: boolean) => {
    sel.value.container_name = on ? '' : `${props.stackSlug ?? 'stack'}-${sel.value.name}`
  },
})

/** Причина, по которой rolling-обновление сервиса невозможно. */
const rollingBlock = computed(() => {
  if (sel.value.container_name.trim()) return 'задан container_name'
  if (sel.value.ports.some((p) => p.host.trim())) return 'порты проброшены на хост'
  if (sel.value.extra.build !== undefined) return 'сервис собирается из Dockerfile'
  return ''
})

/** Алиас, который Dockster проставляет сервису в общих сетях. */
const managedAlias = computed(() =>
  props.stackSlug ? `${props.stackSlug}-${sel.value.name}` : '',
)

// --- порты / тома / healthcheck ---

function addPort(): void {
  sel.value.ports.push({ host: '', container: '' })
}

/** Клик по подсказке: пробрасываем порт на хост тем же номером. */
function addPortFromHint(port: string): void {
  const exists = sel.value.ports.some((p) => p.container.trim() === port)
  if (exists) return
  sel.value.ports.push({ host: port, container: port })
}
function removePort(i: number): void {
  sel.value.ports.splice(i, 1)
}
function addVolume(): void {
  sel.value.volumes.push({ src: '', dst: '' })
}
function removeVolume(i: number): void {
  sel.value.volumes.splice(i, 1)
}

const resourcesSet = computed(() => hasResources(sel.value.resources))

function clearResources(): void {
  sel.value.resources = emptyResources()
}

function toggleHealthcheck(on: boolean): void {
  sel.value.healthcheck = on ? { test: '', interval: '30s', retries: '3', timeout: '5s' } : null
}
</script>

<template>
  <div class="space-y-3">
    <div class="flex items-center justify-between gap-3 flex-wrap">
      <p class="text-xs text-dim">
        Изменения в конструкторе сразу переносятся в YAML на вкладке Compose.
      </p>
      <BaseButton
        variant="primary"
        size="sm"
        :loading="props.saving"
        :disabled="!!parseError"
        @click="emit('save')"
      >
        <Save class="w-4 h-4" />
        Сохранить
      </BaseButton>
    </div>

    <!-- Ссылка на необъявленный том/сеть делает compose-проект невалидным -->
    <div
      v-if="!parseError && missingCount"
      class="card p-3 flex items-start gap-3"
      style="border-color: rgba(245, 158, 11, 0.4)"
    >
      <AlertTriangle class="w-4 h-4 shrink-0 mt-0.5" style="color: #f59e0b" />
      <div class="min-w-0 text-xs">
        <p class="font-medium">Стек не поднимется: есть ссылки на необъявленные ресурсы</p>
        <p class="text-dim mt-1">
          <template v-if="missing.volumes.length">
            тома: <span class="font-mono">{{ missing.volumes.join(', ') }}</span>
          </template>
          <template v-if="missing.volumes.length && missing.networks.length"> · </template>
          <template v-if="missing.networks.length">
            сети: <span class="font-mono">{{ missing.networks.join(', ') }}</span>
          </template>
        </p>
        <button
          type="button"
          class="mt-1.5 underline hover:opacity-80"
          style="color: var(--c-accent)"
          @click="view = missing.volumes.length ? 'volumes' : 'networks'"
        >
          Объявить
        </button>
      </div>
    </div>

    <div v-if="parseError" class="card p-4 flex items-start gap-3">
      <AlertTriangle class="w-5 h-5 shrink-0 mt-0.5" style="color: #f59e0b" />
      <div class="min-w-0">
        <p class="text-sm font-medium">YAML не разобран</p>
        <p class="text-xs text-dim mt-1 font-mono break-words">{{ parseError }}</p>
        <p class="text-xs text-faint mt-2">Исправьте YAML во вкладке Compose.</p>
      </div>
    </div>

    <div v-else class="grid grid-cols-1 md:grid-cols-[15rem_1fr] gap-3 items-start">
      <!-- Список сервисов -->
      <div class="space-y-2">
        <BaseCard title="Сервисы" :padded="false">
          <div class="p-2 space-y-1">
            <button
              v-for="(s, i) in services"
              :key="`${s.name}-${i}`"
              type="button"
              class="w-full text-left px-2.5 py-2 rounded-lg transition-colors"
              :style="
                view === 'service' && i === selectedIdx
                  ? { backgroundColor: 'var(--c-accent-soft)', color: 'var(--c-accent)' }
                  : {}
              "
              @click="selectService(i)"
            >
              <span class="block text-sm font-medium truncate">{{ s.name || '—' }}</span>
              <span class="block font-mono text-[11px] text-faint truncate">
                {{ s.image || 'без образа' }}
              </span>
            </button>

            <p v-if="!services.length" class="text-xs text-faint px-2 py-2">Сервисов пока нет</p>
          </div>
        </BaseCard>

        <!-- Ресурсы стека: то, что раньше правилось только руками в YAML -->
        <BaseCard title="Ресурсы стека" :padded="false">
          <div class="p-2 space-y-1">
            <button
              v-for="r in resourceTabs"
              :key="r.key"
              type="button"
              class="w-full text-left px-2.5 py-2 rounded-lg transition-colors flex items-center justify-between gap-2"
              :style="
                view === r.key
                  ? { backgroundColor: 'var(--c-accent-soft)', color: 'var(--c-accent)' }
                  : {}
              "
              @click="view = r.key"
            >
              <span class="text-sm font-medium">{{ r.label }}</span>
              <span class="flex items-center gap-1.5 shrink-0">
                <span
                  v-if="missing[r.key].length"
                  class="px-1.5 rounded-full text-[10px] font-medium"
                  style="background-color: rgba(245, 158, 11, 0.2); color: #f59e0b"
                  :title="`Не объявлено: ${missing[r.key].join(', ')}`"
                >
                  {{ missing[r.key].length }}
                </span>
                <span class="text-[11px] text-faint">{{ r.count }}</span>
              </span>
            </button>
          </div>
        </BaseCard>

        <!-- Кнопка живёт вне карточки: у BaseCard overflow-hidden, он бы обрезал выпадающий список -->
        <div ref="menuRoot" class="relative">
          <BaseButton size="sm" block @click="toggleMenu">
            <Plus class="w-3.5 h-3.5" />
            Добавить сервис
            <ChevronDown
              class="w-3.5 h-3.5 transition-transform"
              :class="menuOpen ? 'rotate-180' : ''"
            />
          </BaseButton>
          <div
            v-if="menuOpen"
            class="absolute left-0 right-0 z-50 card shadow-xl p-1 max-h-64 overflow-y-auto"
            :class="dropUp ? 'bottom-full mb-1' : 'top-full mt-1'"
            style="background-color: var(--c-surface)"
          >
            <button
              v-for="o in SERVICE_TEMPLATE_OPTIONS"
              :key="o.value"
              type="button"
              class="w-full px-2 py-1.5 rounded-md text-sm text-left hover:opacity-80"
              @click="addService(o.value)"
            >
              {{ o.label }}
            </button>
          </div>
        </div>
      </div>

      <!-- Форма выбранного сервиса -->
      <BaseCard
        v-if="view === 'service' && services.length"
        :title="sel.name || 'Сервис'"
        padded
      >
        <template #actions>
          <BaseButton size="sm" variant="danger" @click="removeService">
            <Trash2 class="w-3.5 h-3.5" />
            Удалить
          </BaseButton>
        </template>

        <div class="space-y-4">
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label class="label">Имя сервиса</label>
              <input v-model="nameDraft" class="field font-mono text-xs" placeholder="web" />
              <p v-if="nameError" class="text-[11px] mt-1" style="color: #f87171">
                {{ nameError }}
              </p>
            </div>
            <div>
              <label class="label">Образ</label>
              <input
                v-model="sel.image"
                class="field font-mono text-xs"
                placeholder="nginx:alpine"
              />
            </div>
            <div>
              <label class="label">Имя контейнера</label>
              <label class="flex items-center gap-2 text-xs cursor-pointer select-none mb-1.5">
                <input v-model="autoContainerName" type="checkbox" class="accent-indigo-500" />
                Генерировать автоматически
              </label>
              <input
                v-if="!autoContainerName"
                v-model="sel.container_name"
                class="field font-mono text-xs"
                placeholder="my-app"
              />
              <p v-else class="text-[11px] text-faint">
                Имя присвоит Docker вида <span class="font-mono">проект-сервис-1</span>.
              </p>
              <p
                class="text-[11px] mt-1"
                :style="rollingBlock ? {} : { color: '#10b981' }"
                :class="rollingBlock ? 'text-faint' : ''"
              >
                <template v-if="rollingBlock">
                  Обновление без простоя недоступно: {{ rollingBlock }}.
                </template>
                <template v-else>Доступно обновление без простоя.</template>
              </p>
            </div>
            <div>
              <label class="label">Политика перезапуска</label>
              <select v-model="sel.restart" class="field text-xs">
                <option v-for="r in RESTART_OPTIONS" :key="r" :value="r">
                  {{ r || 'не задано' }}
                </option>
              </select>
            </div>
          </div>

          <div>
            <label class="label">Команда</label>
            <input
              v-model="sel.command"
              class="field font-mono text-xs"
              placeholder="redis-server --appendonly yes"
            />
          </div>

          <!-- Порты -->
          <div>
            <label class="label">Порты (хост → контейнер)</label>
            <div class="space-y-2">
              <div v-for="(p, i) in sel.ports" :key="i" class="flex items-center gap-2">
                <input v-model="p.host" class="field font-mono text-xs flex-1" placeholder="8080" />
                <span class="text-faint text-xs shrink-0">:</span>
                <input
                  v-model="p.container"
                  class="field font-mono text-xs flex-1"
                  list="service-port-hints"
                  placeholder="80"
                />
                <select v-model="p.proto" class="field text-xs w-24 shrink-0">
                  <option value="">tcp/udp</option>
                  <option value="tcp">tcp</option>
                  <option value="udp">udp</option>
                </select>
                <button
                  type="button"
                  class="p-1.5 rounded-md shrink-0 hover:opacity-70"
                  style="color: #ef4444"
                  title="Удалить"
                  @click="removePort(i)"
                >
                  <Trash2 class="w-3.5 h-3.5" />
                </button>
              </div>
              <p v-if="!sel.ports.length" class="text-xs text-faint">Порты не проброшены</p>

              <!-- Порты, которые сервис уже использует: образ объявил или контейнер слушает -->
              <div v-if="portHints.length" class="flex items-center gap-1.5 flex-wrap">
                <span class="text-[11px] text-faint">порты сервиса:</span>
                <button
                  v-for="h in portHints"
                  :key="h"
                  type="button"
                  class="px-1.5 py-0.5 rounded-md font-mono text-[11px] hover:opacity-80"
                  style="background-color: var(--c-accent-soft); color: var(--c-accent)"
                  title="Добавить проброс этого порта"
                  @click="addPortFromHint(h)"
                >
                  {{ h }}
                </button>
              </div>
              <datalist id="service-port-hints">
                <option v-for="h in portHints" :key="h" :value="h" />
              </datalist>

              <BaseButton size="sm" @click="addPort">
                <Plus class="w-3.5 h-3.5" />
                Добавить порт
              </BaseButton>
            </div>
          </div>

          <!-- Тома -->
          <div>
            <label class="label">Тома (источник → путь в контейнере)</label>
            <div class="space-y-2">
              <div v-for="(v, i) in sel.volumes" :key="i" class="flex items-center gap-2">
                <input
                  v-model="v.src"
                  class="field font-mono text-xs flex-1"
                  placeholder="./data или volume"
                />
                <span class="text-faint text-xs shrink-0">:</span>
                <input
                  v-model="v.dst"
                  class="field font-mono text-xs flex-1"
                  placeholder="/var/lib/data"
                />
                <select v-model="v.mode" class="field text-xs w-20 shrink-0">
                  <option value="">rw</option>
                  <option value="ro">ro</option>
                </select>
                <button
                  type="button"
                  class="p-1.5 rounded-md shrink-0 hover:opacity-70"
                  style="color: #ef4444"
                  title="Удалить"
                  @click="removeVolume(i)"
                >
                  <Trash2 class="w-3.5 h-3.5" />
                </button>
              </div>
              <p v-if="!sel.volumes.length" class="text-xs text-faint">Томов нет</p>
              <BaseButton size="sm" @click="addVolume">
                <Plus class="w-3.5 h-3.5" />
                Добавить том
              </BaseButton>
            </div>
          </div>

          <div>
            <label class="label">Переменные окружения</label>
            <!-- Выключение живёт на вкладке «Переменные»: здесь строка пишется прямо в YAML -->
            <KeyValueEditor
              v-model="sel.environment"
              :secrets="false"
              :toggles="false"
              :preview="false"
            />
          </div>

          <div>
            <label class="label">Зависит от</label>
            <MultiSelect
              v-model="sel.depends_on"
              :options="dependsOptions"
              placeholder="Нет зависимостей"
            />
          </div>

          <div>
            <label class="label">Сети и алиасы</label>
            <ServiceNetworks
              v-model="sel.networks"
              :options="networkNames"
              :managed-alias="managedAlias"
            />
          </div>

          <!-- Ресурсы -->
          <div>
            <label class="label">Ограничение ресурсов</label>
            <div class="grid grid-cols-2 sm:grid-cols-3 gap-2">
              <div>
                <label class="label text-[11px]">CPU, ядер</label>
                <input
                  v-model="sel.resources.cpus"
                  class="field font-mono text-xs"
                  placeholder="0.5"
                />
              </div>
              <div>
                <label class="label text-[11px]">Память</label>
                <input
                  v-model="sel.resources.memory"
                  class="field font-mono text-xs"
                  placeholder="512M"
                />
              </div>
              <div>
                <label class="label text-[11px]">Процессов (pids)</label>
                <input
                  v-model="sel.resources.pids"
                  class="field font-mono text-xs"
                  placeholder="без лимита"
                />
              </div>
              <div>
                <label class="label text-[11px]">CPU резерв</label>
                <input
                  v-model="sel.resources.cpusReserve"
                  class="field font-mono text-xs"
                  placeholder="0.25"
                />
              </div>
              <div>
                <label class="label text-[11px]">Память резерв</label>
                <input
                  v-model="sel.resources.memoryReserve"
                  class="field font-mono text-xs"
                  placeholder="256M"
                />
              </div>
              <div class="flex items-end">
                <BaseButton
                  v-if="resourcesSet"
                  size="sm"
                  block
                  @click="clearResources"
                >
                  Снять лимиты
                </BaseButton>
              </div>
            </div>
            <p class="text-[11px] text-faint mt-1">
              Пишется в <span class="font-mono">deploy.resources</span>. Память — с суффиксом
              (<span class="font-mono">512M</span>, <span class="font-mono">2G</span>), CPU — доли
              ядра. Лимит — жёсткий потолок, резерв — сколько гарантированно доступно. Короткие
              формы <span class="font-mono">mem_limit</span> и
              <span class="font-mono">cpus</span> читаются и переносятся сюда при сохранении.
            </p>
          </div>

          <!-- Healthcheck -->
          <div>
            <label class="flex items-center gap-2 text-sm cursor-pointer select-none">
              <input
                type="checkbox"
                class="accent-indigo-500"
                :checked="!!sel.healthcheck"
                @change="toggleHealthcheck(($event.target as HTMLInputElement).checked)"
              />
              Проверка здоровья (healthcheck)
            </label>
            <div v-if="sel.healthcheck" class="mt-2 space-y-3">
              <div>
                <label class="label">Команда проверки</label>
                <input
                  v-model="sel.healthcheck.test"
                  class="field font-mono text-xs"
                  placeholder="curl -f http://localhost/ || exit 1"
                />
              </div>
              <div class="grid grid-cols-3 gap-2">
                <div>
                  <label class="label">Интервал</label>
                  <input
                    v-model="sel.healthcheck.interval"
                    class="field font-mono text-xs"
                    placeholder="30s"
                  />
                </div>
                <div>
                  <label class="label">Таймаут</label>
                  <input
                    v-model="sel.healthcheck.timeout"
                    class="field font-mono text-xs"
                    placeholder="5s"
                  />
                </div>
                <div>
                  <label class="label">Попыток</label>
                  <input
                    v-model="sel.healthcheck.retries"
                    class="field font-mono text-xs"
                    placeholder="3"
                  />
                </div>
              </div>
            </div>
          </div>

          <div>
            <label class="label">Метки (labels)</label>
            <KeyValueEditor
              v-model="sel.labels"
              :secrets="false"
              :toggles="false"
              :preview="false"
              key-placeholder="traefik.enable"
              value-placeholder="true"
              empty-text="Меток пока нет"
            />
          </div>
        </div>
      </BaseCard>

      <BaseCard v-else-if="view === 'networks'" title="Сети стека" padded>
        <ResourcesEditor
          :model-value="doc?.networks ?? []"
          kind="network"
          :existing="existingNetworks"
          :missing="missing.networks"
          :usage="networkUsage"
          @update:model-value="setNetworks"
        />
      </BaseCard>

      <BaseCard v-else-if="view === 'volumes'" title="Тома стека" padded>
        <ResourcesEditor
          :model-value="doc?.volumes ?? []"
          kind="volume"
          :existing="existingVolumes"
          :missing="missing.volumes"
          :usage="volumeUsage"
          @update:model-value="setVolumes"
        />
      </BaseCard>

      <div v-else class="card">
        <EmptyState
          title="В стеке нет сервисов"
          text="Добавьте сервис из шаблона — он появится в compose-файле."
          :icon="Boxes"
        />
      </div>
    </div>
  </div>
</template>
