<script setup lang="ts">
import { ref } from 'vue'
import { ChevronDown, ChevronRight, Radio, Rocket } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { api, errorMessage } from '@/api'
import type { Deployment } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { useToastStore } from '@/stores/toasts'
import { formatDate, formatDuration } from '@/utils/format'

const props = defineProps<{ stackId: number }>()
const emit = defineEmits<{ open: [number] }>()

const toasts = useToastStore()

const items = ref<Deployment[]>([])
const loading = ref(true)
const expanded = ref<number | null>(null)
const detail = ref<Deployment | null>(null)
const detailLoading = ref(false)

async function load(): Promise<void> {
  try {
    items.value = (await api.deployments.list({ stack_id: props.stackId, limit: 50 })) ?? []
  } catch (e) {
    if (loading.value) toasts.error('Не удалось загрузить историю', errorMessage(e))
  } finally {
    loading.value = false
  }
}

usePolling(load, 5000)

async function toggle(id: number): Promise<void> {
  if (expanded.value === id) {
    expanded.value = null
    detail.value = null
    return
  }
  expanded.value = id
  detail.value = null
  detailLoading.value = true
  try {
    detail.value = await api.deployments.get(id)
  } catch (e) {
    toasts.error('Не удалось загрузить лог деплоя', errorMessage(e))
  } finally {
    detailLoading.value = false
  }
}
</script>

<template>
  <BaseCard title="История деплоев" :padded="false">
    <LoadingBlock v-if="loading" />
    <EmptyState
      v-else-if="!items.length"
      title="Деплоев не было"
      text="Здесь появятся все операции над стеком с их логами."
      :icon="Rocket"
    />
    <div v-else class="divide-y" style="border-color: var(--c-border)">
      <div v-for="d in items" :key="d.id">
        <button
          class="w-full flex items-center gap-3 px-4 py-2.5 text-left hover:opacity-80"
          @click="toggle(d.id)"
        >
          <ChevronDown v-if="expanded === d.id" class="w-3.5 h-3.5 text-faint shrink-0" />
          <ChevronRight v-else class="w-3.5 h-3.5 text-faint shrink-0" />

          <span class="font-mono text-xs text-faint w-12 shrink-0">#{{ d.id }}</span>
          <span class="text-sm font-medium w-28 shrink-0 truncate">{{ d.kind }}</span>
          <StatusBadge :status="d.status" size="xs" />
          <span class="text-xs text-dim whitespace-nowrap">{{ formatDate(d.started_at) }}</span>
          <span class="text-xs text-faint whitespace-nowrap">
            {{ formatDuration(d.duration_ms) }}
          </span>
          <span v-if="d.error" class="text-xs truncate flex-1" style="color: #f87171">
            {{ d.error }}
          </span>
        </button>

        <div v-if="expanded === d.id" class="px-4 pb-3">
          <div class="flex items-center gap-2 mb-2">
            <BaseButton v-if="d.status === 'running'" size="xs" variant="primary" @click="emit('open', d.id)">
              <Radio class="w-3.5 h-3.5" />
              Открыть живой лог
            </BaseButton>
            <span v-if="detail?.finished_at" class="text-xs text-faint">
              завершён {{ formatDate(detail.finished_at) }}
            </span>
          </div>

          <LoadingBlock v-if="detailLoading" text="Загрузка лога…" />
          <template v-else-if="detail">
            <div
              v-if="detail.error"
              class="text-xs px-3 py-2 rounded-lg mb-2 whitespace-pre-wrap break-words"
              style="background: rgba(239, 68, 68, 0.12); color: #f87171"
            >
              {{ detail.error }}
            </div>
            <pre
              class="font-mono text-xs p-3 rounded-lg overflow-auto max-h-96 whitespace-pre-wrap break-all"
              style="border: 1px solid var(--c-border); background-color: #0a0c10; color: #cdd3de"
              >{{ detail.log || 'Лог пуст' }}</pre
            >
          </template>
        </div>
      </div>
    </div>
  </BaseCard>
</template>
