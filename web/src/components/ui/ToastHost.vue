<script setup lang="ts">
import { useToastStore, type ToastKind } from '@/stores/toasts'
import { CheckCircle2, XCircle, Info, AlertTriangle, X } from 'lucide-vue-next'

const toasts = useToastStore()

const icons: Record<ToastKind, unknown> = {
  success: CheckCircle2,
  error: XCircle,
  info: Info,
  warning: AlertTriangle,
}

const colors: Record<ToastKind, string> = {
  success: '#22c55e',
  error: '#ef4444',
  info: '#6366f1',
  warning: '#eab308',
}
</script>

<template>
  <Teleport to="body">
    <div class="fixed bottom-4 right-4 z-[60] flex flex-col gap-2 w-[22rem] max-w-[calc(100vw-2rem)]">
      <div
        v-for="t in toasts.items"
        :key="t.id"
        class="card anim-in shadow-lg p-3 flex items-start gap-2.5"
        style="background-color: var(--c-surface)"
      >
        <component :is="icons[t.kind]" class="w-4 h-4 mt-0.5 shrink-0" :style="{ color: colors[t.kind] }" />
        <div class="min-w-0 flex-1">
          <p class="text-sm font-medium break-words">{{ t.title }}</p>
          <p v-if="t.text" class="text-xs text-dim mt-0.5 break-words whitespace-pre-line">
            {{ t.text }}
          </p>
        </div>
        <button class="text-faint hover:opacity-70 p-0.5" @click="toasts.dismiss(t.id)">
          <X class="w-3.5 h-3.5" />
        </button>
      </div>
    </div>
  </Teleport>
</template>
