<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { Copy, KeyRound, RefreshCw } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import { api, errorMessage } from '@/api'
import type { SSHKeyInfo } from '@/api/types'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'

const emit = defineEmits<{ loaded: [SSHKeyInfo] }>()

const toasts = useToastStore()
const confirm = useConfirmStore()

const info = ref<SSHKeyInfo | null>(null)
const loading = ref(false)
const generating = ref(false)
const error = ref('')

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const res = await api.nodes.sshKey()
    info.value = res
    emit('loaded', res)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

async function generate(): Promise<void> {
  // Пересоздание рвёт доступ ко всем машинам, где лежит старый ключ
  if (info.value?.exists) {
    const res = await confirm.ask({
      title: 'Создать новый ключ?',
      text: 'Старый ключ будет потерян навсегда. Машины, в authorized_keys которых он лежит, перестанут пускать Dockster — новый ключ придётся разложить заново.',
      confirmLabel: 'Создать заново',
      danger: true,
    })
    if (!res.ok) return
  }
  generating.value = true
  error.value = ''
  try {
    const res = await api.nodes.generateSshKey()
    info.value = res
    emit('loaded', res)
    toasts.success('Ключ создан', res.fingerprint)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    generating.value = false
  }
}

async function copy(): Promise<void> {
  if (!info.value) return
  try {
    await navigator.clipboard.writeText(info.value.public_key)
    toasts.success('Публичный ключ скопирован')
  } catch {
    toasts.error('Не удалось скопировать')
  }
}

onMounted(load)

defineExpose({ reload: load })
</script>

<template>
  <div
    class="rounded-lg border p-3 space-y-2"
    style="border-color: var(--c-border); background-color: var(--c-surface-2)"
  >
    <div v-if="loading && !info" class="text-xs text-dim">Читаем ключ…</div>

    <template v-else-if="info?.exists">
      <div class="flex items-center gap-2">
        <KeyRound class="w-3.5 h-3.5 text-dim shrink-0" />
        <span class="text-xs font-medium">Публичный ключ Dockster</span>
        <div class="flex-1"></div>
        <BaseButton size="xs" :loading="generating" title="Создать заново" @click="generate">
          <RefreshCw v-if="!generating" class="w-3.5 h-3.5" />
        </BaseButton>
        <BaseButton size="xs" @click="copy">
          <Copy class="w-3.5 h-3.5" />
          Скопировать
        </BaseButton>
      </div>
      <pre
        class="font-mono text-[11px] whitespace-pre-wrap break-all rounded-lg p-2.5"
        style="background-color: #0a0c10; color: #cdd3de"
        >{{ info.public_key }}</pre
      >
      <p class="text-[11px] text-faint">
        Положите его в <code class="font-mono">~/.ssh/authorized_keys</code> машины или укажите при
        заказе сервера — тогда пароль не понадобится.
      </p>
      <p v-if="info.fingerprint" class="text-[11px] text-faint font-mono">
        {{ info.fingerprint }}
      </p>
    </template>

    <template v-else>
      <p class="text-xs text-dim">
        Ключа ещё нет. Создайте его, затем положите публичную часть на машину — Dockster будет ходить
        по нему без пароля.
      </p>
      <BaseButton size="xs" variant="primary" :loading="generating" @click="generate">
        <KeyRound v-if="!generating" class="w-3.5 h-3.5" />
        Создать ключ
      </BaseButton>
    </template>

    <p v-if="error" class="text-[11px]" style="color: #f87171">{{ error }}</p>
  </div>
</template>
