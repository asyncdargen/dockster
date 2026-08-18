<script setup lang="ts">
import { computed, ref, type Component } from 'vue'
import {
  Boxes,
  CircleArrowUp,
  CircleStop,
  Download,
  Play,
  RefreshCcw,
  Repeat,
  RotateCw,
  Server,
} from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { api, errorMessage } from '@/api'
import type { Stack, StackAction, StackService } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { DOWN_HINT } from '@/composables/useStackActions'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{ stack: Stack; busy: StackAction | null }>()
const emit = defineEmits<{ action: [StackAction]; rolling: [string] }>()

const toasts = useToastStore()
const services = ref<StackService[]>([])
const loading = ref(true)

// Панель действий над стеком
const ACTIONS: { key: StackAction; label: string; icon: Component; title: string }[] = [
  { key: 'up', label: 'Запустить', icon: Play, title: 'Поднимет контейнеры стека' },
  { key: 'down', label: 'Остановить', icon: CircleStop, title: DOWN_HINT },
  { key: 'restart', label: 'Перезапустить', icon: RotateCw, title: 'Перезапустит контейнеры' },
  {
    key: 'recreate',
    label: 'Пересоздать',
    icon: RefreshCcw,
    title: 'Пересоздаст контейнеры с нуля',
  },
  { key: 'pull', label: 'Загрузить образы', icon: Download, title: 'Скачает свежие образы' },
  { key: 'update', label: 'Обновить', icon: CircleArrowUp, title: 'Скачает образы и поднимет стек' },
  {
    key: 'rolling',
    label: 'Плавно обновить',
    icon: Repeat,
    title: 'Обновит сервисы по одному, без простоя',
  },
]

async function load(): Promise<void> {
  try {
    services.value = (await api.stacks.services(props.stack.id)) ?? []
  } catch (e) {
    if (loading.value) toasts.error('Не удалось загрузить сервисы', errorMessage(e))
  } finally {
    loading.value = false
  }
}

usePolling(load, 5000)

const serviceCount = computed(() => services.value.length || (props.stack.services ?? []).length)
</script>

<template>
  <div class="space-y-4">
    <!-- Сводные плитки -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-3">
      <div class="card px-3 py-2.5">
        <p class="text-[11px] text-faint">Статус</p>
        <div class="mt-1 flex items-center gap-2 flex-wrap">
          <StatusBadge :status="stack.status" />
          <span v-if="stack.node_name" class="inline-flex items-center gap-1 text-[11px] text-dim">
            <Server class="w-3 h-3" />
            {{ stack.node_name }}
          </span>
        </div>
      </div>
      <div class="card px-3 py-2.5">
        <p class="text-[11px] text-faint">Контейнеры</p>
        <p class="text-lg font-semibold mt-0.5">{{ stack.running }}/{{ stack.total }}</p>
      </div>
      <div class="card px-3 py-2.5">
        <p class="text-[11px] text-faint">Сервисы</p>
        <p class="text-lg font-semibold mt-0.5">{{ serviceCount }}</p>
      </div>
      <div class="card px-3 py-2.5">
        <p class="text-[11px] text-faint">Авто-обновление</p>
        <p class="text-lg font-semibold mt-0.5">{{ stack.auto_update ? 'вкл' : 'выкл' }}</p>
      </div>
    </div>

    <BaseCard title="Действия">
      <div class="flex flex-wrap gap-2">
        <BaseButton
          v-for="a in ACTIONS"
          :key="a.key"
          size="sm"
          :variant="a.key === 'up' ? 'primary' : a.key === 'down' ? 'danger' : 'default'"
          :title="a.title"
          :loading="busy === a.key"
          :disabled="busy !== null && busy !== a.key"
          @click="emit('action', a.key)"
        >
          <component :is="a.icon" v-if="busy !== a.key" class="w-3.5 h-3.5" />
          {{ a.label }}
        </BaseButton>
      </div>
    </BaseCard>

    <BaseCard title="Сервисы" :padded="false">
      <LoadingBlock v-if="loading" />
      <EmptyState
        v-else-if="!services.length"
        title="Сервисов нет"
        text="Опишите сервисы в compose-файле на вкладке «Compose»."
        :icon="Boxes"
      />
      <div v-else class="divide-y" style="border-color: var(--c-border)">
        <div
          v-for="s in services"
          :key="s.name"
          class="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-4 py-2.5"
        >
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2 flex-wrap">
              <span class="text-sm font-medium truncate">{{ s.name }}</span>
              <StatusBadge :status="s.health" size="xs" />
              <span
                v-if="s.rolling_capable"
                class="text-[10px] px-1.5 py-0.5 rounded"
                style="background-color: var(--c-accent-soft); color: var(--c-accent)"
              >
                rolling
              </span>
              <span v-if="s.replicas > 1" class="text-[11px] text-faint">×{{ s.replicas }}</span>
            </div>
            <p class="text-xs font-mono text-dim truncate mt-0.5">{{ s.image || '—' }}</p>
          </div>

          <div class="flex items-center gap-1 flex-wrap">
            <span
              v-for="p in s.ports ?? []"
              :key="p"
              class="text-[10px] font-mono px-1.5 py-0.5 rounded"
              style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
            >
              {{ p }}
            </span>
          </div>

          <BaseButton
            size="xs"
            :disabled="!s.rolling_capable || busy !== null"
            :title="
              s.rolling_capable
                ? 'Rolling-обновление сервиса'
                : 'Недоступно: нужны свободные порты / сервис несовместим с rolling'
            "
            @click="emit('rolling', s.name)"
          >
            <Repeat class="w-3.5 h-3.5" />
            Rolling
          </BaseButton>
        </div>
      </div>
    </BaseCard>
  </div>
</template>
