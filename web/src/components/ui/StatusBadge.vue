<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{ status: string; label?: string; dot?: boolean; size?: 'xs' | 'sm' }>(),
  { dot: true, size: 'sm' },
)

// Палитра статусов: running — зелёный, partial/starting — жёлтый, stopped — серый, error — красный
const map: Record<string, { c: string; bg: string; label: string }> = {
  running: { c: '#22c55e', bg: 'rgba(34,197,94,0.12)', label: 'работает' },
  healthy: { c: '#22c55e', bg: 'rgba(34,197,94,0.12)', label: 'healthy' },
  success: { c: '#22c55e', bg: 'rgba(34,197,94,0.12)', label: 'успешно' },
  up: { c: '#22c55e', bg: 'rgba(34,197,94,0.12)', label: 'up' },
  online: { c: '#22c55e', bg: 'rgba(34,197,94,0.12)', label: 'на связи' },
  offline: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: 'не на связи' },
  partial: { c: '#eab308', bg: 'rgba(234,179,8,0.12)', label: 'частично' },
  starting: { c: '#eab308', bg: 'rgba(234,179,8,0.12)', label: 'запускается' },
  restarting: { c: '#eab308', bg: 'rgba(234,179,8,0.12)', label: 'перезапуск' },
  paused: { c: '#eab308', bg: 'rgba(234,179,8,0.12)', label: 'пауза' },
  stopped: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: 'остановлен' },
  exited: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: 'exited' },
  created: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: 'создан' },
  none: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: '—' },
  unknown: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: 'неизвестно' },
  down: { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: 'выключен' },
  error: { c: '#ef4444', bg: 'rgba(239,68,68,0.12)', label: 'ошибка' },
  failed: { c: '#ef4444', bg: 'rgba(239,68,68,0.12)', label: 'ошибка' },
  unhealthy: { c: '#ef4444', bg: 'rgba(239,68,68,0.12)', label: 'unhealthy' },
  dead: { c: '#ef4444', bg: 'rgba(239,68,68,0.12)', label: 'dead' },
}

const info = computed(
  () => map[props.status] ?? { c: '#8b93a1', bg: 'rgba(139,147,161,0.12)', label: props.status },
)
const text = computed(() => props.label ?? info.value.label)
</script>

<template>
  <span
    class="inline-flex items-center gap-1.5 rounded-md font-medium border"
    :class="size === 'xs' ? 'text-[10px] px-1.5 py-0.5' : 'text-xs px-2 py-0.5'"
    :style="{ color: info.c, backgroundColor: info.bg, borderColor: info.bg }"
  >
    <span
      v-if="dot"
      class="rounded-full"
      :class="size === 'xs' ? 'w-1 h-1' : 'w-1.5 h-1.5'"
      :style="{ backgroundColor: info.c }"
    />
    {{ text }}
  </span>
</template>
