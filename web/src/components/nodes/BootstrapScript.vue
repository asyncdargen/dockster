<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ChevronDown, ChevronRight, Copy, RefreshCw } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import { api, errorMessage } from '@/api'
import type { BootstrapInfo } from '@/api/types'
import { useToastStore } from '@/stores/toasts'

const emit = defineEmits<{ loaded: [BootstrapInfo] }>()

const toasts = useToastStore()

const info = ref<BootstrapInfo | null>(null)
const loading = ref(false)
const error = ref('')
const open = ref(true)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const res = await api.nodes.bootstrap()
    info.value = res
    emit('loaded', res)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

async function copy(text: string, what: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    toasts.success(what)
  } catch {
    toasts.error('Не удалось скопировать')
  }
}

onMounted(() => {
  open.value = true
  void load()
})
</script>

<template>
  <div class="space-y-3">
    <div v-if="loading && !info" class="text-xs text-dim">Готовим скрипт установки…</div>

    <div v-else-if="error" class="flex items-center gap-2">
      <p class="text-xs flex-1" style="color: #f87171">{{ error }}</p>
      <BaseButton size="xs" :loading="loading" @click="load">
        <RefreshCw v-if="!loading" class="w-3.5 h-3.5" />
        Ещё раз
      </BaseButton>
    </div>

    <template v-else-if="info">
      <div>
        <div class="flex items-center gap-2 mb-1.5">
          <button
            class="flex items-center gap-1.5 text-xs font-medium"
            @click="open = !open"
          >
            <component :is="open ? ChevronDown : ChevronRight" class="w-3.5 h-3.5 text-dim" />
            Скрипт полной установки
          </button>
          <div class="flex-1"></div>
          <BaseButton size="xs" :loading="loading" title="Сгенерировать заново" @click="load">
            <RefreshCw v-if="!loading" class="w-3.5 h-3.5" />
          </BaseButton>
          <BaseButton size="xs" @click="copy(info.script, 'Скрипт скопирован')">
            <Copy class="w-3.5 h-3.5" />
            Скопировать скрипт
          </BaseButton>
        </div>
        <pre
          v-if="open"
          class="font-mono text-[11px] whitespace-pre overflow-auto max-h-56 rounded-lg p-3"
          style="background-color: #0a0c10; color: #cdd3de"
          >{{ info.script }}</pre
        >
        <p class="text-[11px] text-faint mt-1.5">
          Запустите его на новой машине от root: он поставит докер, вытянет образ
          <code class="font-mono">{{ info.image }}</code> и поднимет агента. В конце скрипт напечатает
          адрес узла и токен — их и нужно вписать в форму.
        </p>
      </div>

      <div>
        <div class="flex items-center gap-2 mb-1.5">
          <span class="text-xs font-medium">Если докер уже стоит</span>
          <div class="flex-1"></div>
          <BaseButton size="xs" @click="copy(info.command, 'Команда скопирована')">
            <Copy class="w-3.5 h-3.5" />
            Скопировать
          </BaseButton>
        </div>
        <pre
          class="font-mono text-[11px] whitespace-pre overflow-x-auto rounded-lg p-3"
          style="background-color: #0a0c10; color: #cdd3de"
          >{{ info.command }}</pre
        >
        <p class="text-[11px] text-faint mt-1.5">
          Контейнер <code class="font-mono">{{ info.container }}</code> займёт порт
          <code class="font-mono">{{ info.port }}</code
          >, данные лягут в <code class="font-mono">{{ info.data_dir }}</code
          >. Путь внутри контейнера и на хосте обязан совпадать, иначе агент не найдёт файлы стеков.
        </p>
      </div>
    </template>
  </div>
</template>
