<script setup lang="ts">
import { computed } from 'vue'

export interface Series {
  label: string
  color: string
  /** Значения в процентах 0..100 */
  values: number[]
  /** Текст текущего значения справа от легенды */
  current?: string
}

const props = withDefaults(defineProps<{ series: Series[]; height?: number }>(), { height: 120 })

const W = 600

function path(values: number[], close: boolean): string {
  if (!values.length) return ''
  const h = props.height
  const n = Math.max(values.length - 1, 1)
  const pts = values.map((v, i) => {
    const x = (i / n) * W
    const y = h - (Math.max(0, Math.min(100, v)) / 100) * (h - 6) - 3
    return [x, y] as const
  })
  let d = `M ${pts[0][0].toFixed(2)} ${pts[0][1].toFixed(2)}`
  for (let i = 1; i < pts.length; i++) d += ` L ${pts[i][0].toFixed(2)} ${pts[i][1].toFixed(2)}`
  if (close) d += ` L ${W} ${h} L 0 ${h} Z`
  return d
}

const grid = computed(() => [0.25, 0.5, 0.75].map((p) => props.height * p))
const empty = computed(() => props.series.every((s) => s.values.length === 0))
</script>

<template>
  <div>
    <div class="flex items-center gap-4 flex-wrap mb-2">
      <div v-for="s in series" :key="s.label" class="flex items-center gap-1.5 text-xs">
        <span class="w-2 h-2 rounded-sm" :style="{ backgroundColor: s.color }" />
        <span class="text-dim">{{ s.label }}</span>
        <span v-if="s.current" class="font-mono font-medium">{{ s.current }}</span>
      </div>
    </div>

    <div class="relative w-full" :style="{ height: height + 'px' }">
      <svg
        :viewBox="`0 0 ${W} ${height}`"
        preserveAspectRatio="none"
        class="w-full h-full rounded-lg"
        style="background-color: var(--c-surface-2)"
      >
        <line
          v-for="(y, i) in grid"
          :key="i"
          x1="0"
          :y1="y"
          :x2="W"
          :y2="y"
          stroke="currentColor"
          stroke-width="1"
          class="text-faint"
          stroke-dasharray="3 4"
          opacity="0.35"
          vector-effect="non-scaling-stroke"
        />
        <template v-for="s in series" :key="s.label">
          <path :d="path(s.values, true)" :fill="s.color" opacity="0.14" />
          <path
            :d="path(s.values, false)"
            fill="none"
            :stroke="s.color"
            stroke-width="1.75"
            vector-effect="non-scaling-stroke"
            stroke-linejoin="round"
          />
        </template>
      </svg>
      <div
        v-if="empty"
        class="absolute inset-0 flex items-center justify-center text-xs text-faint"
      >
        Ожидание данных…
      </div>
    </div>
  </div>
</template>
