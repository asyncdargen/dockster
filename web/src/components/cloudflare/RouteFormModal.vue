<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import { api, errorMessage } from '@/api'
import type { CFRoute, CFRoutePayload, StackService } from '@/api/types'
import { containerPortOf } from '@/utils/composeModel'
import { useCloudflareStore } from '@/stores/cloudflare'
import { useStacksStore } from '@/stores/stacks'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{
  modelValue: boolean
  route?: CFRoute | null
  /** Стек задан снаружи (страница стека) — выбор стека скрываем. */
  stackId?: number
  stackName?: string
}>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; saved: [] }>()

const cf = useCloudflareStore()
const stacks = useStacksStore()
const toasts = useToastStore()

/** Стек зафиксирован пропом — список стеков не грузим и не показываем. */
const lockedStack = computed(() => Boolean(props.stackId))

const hostname = ref('')
const zoneId = ref('')
const selectedStack = ref(0)
const service = ref('')
const port = ref(80)
const scheme = ref('http')
const path = ref('')
const createDns = ref(true)

const services = ref<StackService[]>([])
const loadingServices = ref(false)
const saving = ref(false)
const error = ref('')
// Пока идёт заполнение формы, авто-подстановки отключены
const hydrating = ref(false)

const isEdit = computed(() => Boolean(props.route))

/** Достаёт порт контейнера из строки вида "8080:80/tcp" или "127.0.0.1:3000:${APP_PORT:-3000}". */
function firstPort(ports: string[] | null): number | null {
  const raw = (ports ?? [])[0]
  if (!raw) return null
  return containerPortOf(raw)
}

function applyServicePort(): void {
  const p = firstPort(services.value.find((s) => s.name === service.value)?.ports ?? null)
  if (p) port.value = p
}

async function loadServices(id: number, keepSelection: boolean): Promise<void> {
  if (!id) {
    services.value = []
    service.value = ''
    return
  }
  loadingServices.value = true
  try {
    services.value = (await api.stacks.services(id)) ?? []
    if (!keepSelection || !services.value.some((s) => s.name === service.value)) {
      service.value = services.value[0]?.name ?? ''
    }
  } catch (e) {
    services.value = []
    toasts.error('Не удалось получить сервисы стека', errorMessage(e))
  } finally {
    loadingServices.value = false
  }
}

watch(
  () => props.modelValue,
  async (open) => {
    if (!open) return
    const r = props.route ?? null
    hydrating.value = true
    error.value = ''
    hostname.value = r?.hostname ?? ''
    zoneId.value = r?.zone_id ?? cf.zones[0]?.id ?? ''
    service.value = r?.service ?? ''
    port.value = r?.port ?? 80
    scheme.value = r?.scheme || 'http'
    path.value = r?.path ?? ''
    createDns.value = r ? false : true

    if (!lockedStack.value && !stacks.items.length) {
      try {
        await stacks.fetchAll()
      } catch (e) {
        toasts.error('Не удалось загрузить стеки', errorMessage(e))
      }
    }
    selectedStack.value = r?.stack_id ?? props.stackId ?? stacks.items[0]?.id ?? 0
    await loadServices(selectedStack.value, true)
    hydrating.value = false
    if (!r) applyServicePort()
  },
)

watch(selectedStack, (id) => {
  if (hydrating.value) return
  void loadServices(id, false)
})

watch(service, () => {
  if (hydrating.value) return
  applyServicePort()
})

// Зона подбирается по домену автоматически
watch(hostname, (h) => {
  if (hydrating.value) return
  const host = h.trim().toLowerCase()
  const z = cf.zones.find((x) => host === x.name || host.endsWith(`.${x.name}`))
  if (z) zoneId.value = z.id
})

function close(): void {
  emit('update:modelValue', false)
}

async function submit(): Promise<void> {
  const host = hostname.value.trim().toLowerCase()
  if (!host) {
    error.value = 'Укажите hostname'
    return
  }
  if (!zoneId.value) {
    error.value = 'Выберите зону'
    return
  }
  if (!selectedStack.value) {
    error.value = 'Выберите стек'
    return
  }
  if (!service.value) {
    error.value = 'Выберите сервис'
    return
  }
  if (!Number.isInteger(port.value) || port.value < 1 || port.value > 65535) {
    error.value = 'Порт должен быть числом от 1 до 65535'
    return
  }

  const payload: CFRoutePayload = {
    hostname: host,
    zone_id: zoneId.value,
    stack_id: selectedStack.value,
    service: service.value,
    port: port.value,
    scheme: scheme.value,
    path: path.value.trim(),
    create_dns: createDns.value,
  }

  saving.value = true
  error.value = ''
  try {
    if (props.route) {
      await api.cloudflare.updateRoute(props.route.id, payload)
      await cf.fetchRoutes()
      toasts.success('Маршрут обновлён', host)
    } else {
      await cf.createRoute(payload)
      toasts.success('Маршрут создан', host)
    }
    emit('saved')
    close()
  } catch (e) {
    toasts.error(props.route ? 'Не удалось обновить маршрут' : 'Не удалось создать маршрут', errorMessage(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseModal
    :model-value="modelValue"
    :title="isEdit ? 'Редактирование маршрута' : lockedStack ? 'Новый домен' : 'Новый маршрут'"
    width="40rem"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div class="space-y-4">
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div>
          <label class="label">Hostname</label>
          <input
            v-model="hostname"
            class="field font-mono text-xs"
            placeholder="app.example.com"
            autocomplete="off"
          />
        </div>
        <div>
          <label class="label">Зона</label>
          <select v-model="zoneId" class="field" :disabled="!cf.zones.length">
            <option v-for="z in cf.zones" :key="z.id" :value="z.id">{{ z.name }}</option>
          </select>
          <p v-if="!cf.zones.length" class="text-xs mt-1.5" style="color: #fbbf24">
            Список зон пуст — он доступен только в режиме API-токена.
          </p>
        </div>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div>
          <label class="label">Стек</label>
          <div
            v-if="lockedStack"
            class="field flex items-center text-sm truncate"
            style="opacity: 0.75"
          >
            {{ stackName || `#${selectedStack}` }}
          </div>
          <select v-else v-model.number="selectedStack" class="field">
            <option v-for="s in stacks.items" :key="s.id" :value="s.id">{{ s.name }}</option>
          </select>
        </div>
        <div>
          <label class="label">
            Сервис
            <span v-if="loadingServices" class="text-faint">— загрузка…</span>
          </label>
          <select v-model="service" class="field" :disabled="loadingServices || !services.length">
            <option v-for="s in services" :key="s.name" :value="s.name">{{ s.name }}</option>
          </select>
        </div>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
        <div>
          <label class="label">Порт контейнера</label>
          <input v-model.number="port" type="number" min="1" max="65535" class="field" />
        </div>
        <div>
          <label class="label">Схема</label>
          <select v-model="scheme" class="field">
            <option value="http">http</option>
            <option value="https">https</option>
          </select>
        </div>
        <div>
          <label class="label">Path (необязательно)</label>
          <input v-model="path" class="field font-mono text-xs" placeholder="/api" />
        </div>
      </div>

      <label class="flex items-center gap-2 text-sm cursor-pointer">
        <input v-model="createDns" type="checkbox" class="accent-indigo-500" />
        Создать CNAME-запись в DNS Cloudflare
      </label>

      <p v-if="error" class="text-xs" style="color: #f87171">{{ error }}</p>
    </div>

    <template #footer>
      <BaseButton size="sm" @click="close">Отмена</BaseButton>
      <BaseButton size="sm" variant="primary" :loading="saving" @click="submit">
        {{ isEdit ? 'Сохранить' : 'Создать' }}
      </BaseButton>
    </template>
  </BaseModal>
</template>
