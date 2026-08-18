<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Component } from 'vue'
import { Check, KeyRound, Save, ShieldCheck, Ticket } from 'lucide-vue-next'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import { api, errorMessage } from '@/api'
import type { CFAccount, CFStatus } from '@/api/types'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{ status: CFStatus | null }>()
const emit = defineEmits<{ saved: []; cancel: [] }>()

const toasts = useToastStore()

type SetupMode = 'api' | 'token'

const modeOptions: { key: SetupMode; title: string; text: string; icon: Component }[] = [
  {
    key: 'api',
    title: 'API-токен',
    text: 'Полная интеграция: управление туннелями, зонами, DNS-записями и маршрутами из Dockster.',
    icon: KeyRound,
  },
  {
    key: 'token',
    title: 'Токен туннеля',
    text: 'Быстрый запуск: Dockster только поднимает cloudflared с готовым токеном из панели Cloudflare.',
    icon: Ticket,
  },
]

const mode = ref<SetupMode>('api')
const apiToken = ref('')
const tunnelToken = ref('')
const accounts = ref<CFAccount[]>([])
const accountId = ref('')
const verified = ref(false)
const verifying = ref(false)
const saving = ref(false)

// Режим по умолчанию берём из текущего статуса
watch(
  () => props.status?.mode,
  (m) => {
    if (m === 'api' || m === 'token') mode.value = m
  },
  { immediate: true },
)

// Смена режима сбрасывает результат проверки
watch(mode, () => {
  verified.value = false
  accounts.value = []
  accountId.value = ''
})

const canSave = computed(() =>
  mode.value === 'api'
    ? Boolean(apiToken.value.trim() && accountId.value)
    : Boolean(tunnelToken.value.trim()),
)

async function verify(): Promise<void> {
  const token = apiToken.value.trim()
  if (!token) {
    toasts.error('Введите API-токен')
    return
  }
  verifying.value = true
  try {
    const res = await api.cloudflare.verify(token)
    accounts.value = res.accounts ?? []
    verified.value = res.ok
    if (!res.ok) {
      toasts.error('Cloudflare отклонил токен', 'Проверьте права и срок действия токена')
      return
    }
    const current = accounts.value.find((a) => a.id === props.status?.account_id)
    accountId.value = current?.id ?? accounts.value[0]?.id ?? ''
    toasts.success('Токен принят', `Доступно аккаунтов: ${accounts.value.length}`)
  } catch (e) {
    verified.value = false
    toasts.error('Не удалось проверить токен', errorMessage(e))
  } finally {
    verifying.value = false
  }
}

async function save(): Promise<void> {
  saving.value = true
  try {
    if (mode.value === 'api') {
      await api.cloudflare.setConfig({
        mode: 'api',
        api_token: apiToken.value.trim(),
        account_id: accountId.value,
      })
    } else {
      await api.cloudflare.setConfig({ mode: 'token', tunnel_token: tunnelToken.value.trim() })
    }
    toasts.success('Настройки Cloudflare сохранены')
    apiToken.value = ''
    tunnelToken.value = ''
    emit('saved')
  } catch (e) {
    toasts.error('Не удалось сохранить настройки', errorMessage(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseCard title="Подключение Cloudflare" subtitle="Шаг 1 — выберите режим интеграции">
    <template v-if="props.status?.configured" #actions>
      <BaseButton size="sm" @click="emit('cancel')">Отмена</BaseButton>
    </template>

    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <button
        v-for="opt in modeOptions"
        :key="opt.key"
        class="text-left rounded-xl border p-4 transition-colors"
        :style="
          mode === opt.key
            ? {
                borderColor: 'var(--c-accent)',
                backgroundColor: 'var(--c-accent-soft)',
              }
            : { borderColor: 'var(--c-border)', backgroundColor: 'var(--c-surface-2)' }
        "
        @click="mode = opt.key"
      >
        <div class="flex items-start gap-3">
          <span
            class="shrink-0 mt-0.5 w-8 h-8 rounded-lg flex items-center justify-center"
            :style="{
              backgroundColor: mode === opt.key ? 'var(--c-accent)' : 'var(--c-surface)',
              color: mode === opt.key ? '#fff' : 'var(--c-text-dim)',
            }"
          >
            <component :is="opt.icon" class="w-4 h-4" />
          </span>
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <span class="text-sm font-medium">{{ opt.title }}</span>
              <Check v-if="mode === opt.key" class="w-3.5 h-3.5 accent" />
            </div>
            <p class="text-xs text-dim mt-1 leading-snug">{{ opt.text }}</p>
          </div>
        </div>
      </button>
    </div>

    <!-- Шаг 2: режим API -->
    <div v-if="mode === 'api'" class="mt-5 space-y-4 max-w-2xl">
      <div>
        <label class="label">API-токен</label>
        <div class="flex items-start gap-2">
          <input
            v-model="apiToken"
            type="password"
            class="field font-mono text-xs"
            autocomplete="off"
            placeholder="Cloudflare API Token"
            @keyup.enter="verify"
          />
          <BaseButton size="sm" :loading="verifying" @click="verify">
            <ShieldCheck class="w-4 h-4" />
            Проверить
          </BaseButton>
        </div>
        <p class="text-xs text-faint mt-1.5 leading-snug">
          Токен не хранится в открытом виде и не возвращается обратно — чтобы изменить настройки,
          введите его заново.
        </p>
      </div>

      <div v-if="verified">
        <label class="label">Аккаунт Cloudflare</label>
        <select v-model="accountId" class="field">
          <option v-for="a in accounts" :key="a.id" :value="a.id">
            {{ a.name }} — {{ a.id }}
          </option>
        </select>
        <p v-if="!accounts.length" class="text-xs mt-1.5" style="color: #fbbf24">
          У токена нет доступа ни к одному аккаунту.
        </p>
      </div>
    </div>

    <!-- Шаг 2: режим токена туннеля -->
    <div v-else class="mt-5 space-y-4 max-w-2xl">
      <div>
        <label class="label">Токен туннеля</label>
        <input
          v-model="tunnelToken"
          type="password"
          class="field font-mono text-xs"
          autocomplete="off"
          placeholder="eyJhIjoiN..."
        />
        <p class="text-xs text-faint mt-1.5 leading-snug">
          Скопируйте токен из Cloudflare Zero Trust → Networks → Tunnels → Install connector.
          Маршруты и DNS в этом режиме настраиваются на стороне Cloudflare.
        </p>
      </div>
    </div>

    <div
      class="mt-5 rounded-lg border p-3 text-xs text-dim leading-relaxed"
      style="border-color: var(--c-border); background-color: var(--c-surface-2)"
    >
      <p class="font-medium mb-1" style="color: var(--c-text)">Права API-токена</p>
      <ul class="space-y-0.5">
        <li>Account → Cloudflare Tunnel: <span class="font-mono">Edit</span></li>
        <li>Zone → DNS: <span class="font-mono">Edit</span> для зон, которые будете публиковать</li>
        <li>Zone → Zone: <span class="font-mono">Read</span> — по зонам определяется аккаунт</li>
      </ul>
      <p class="mt-2">
        Разрешение <span class="font-mono">Account Settings: Read</span> не требуется: если токен
        не видит список аккаунтов, Dockster возьмёт аккаунт из доступных зон.
      </p>
    </div>

    <div class="mt-4">
      <BaseButton variant="primary" size="sm" :disabled="!canSave" :loading="saving" @click="save">
        <Save class="w-4 h-4" />
        Сохранить
      </BaseButton>
    </div>
  </BaseCard>
</template>
