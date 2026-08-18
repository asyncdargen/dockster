<script setup lang="ts">
import { computed } from 'vue'
import { Loader2 } from 'lucide-vue-next'

const props = withDefaults(
  defineProps<{
    variant?: 'primary' | 'default' | 'ghost' | 'danger' | 'success'
    size?: 'sm' | 'md' | 'xs'
    loading?: boolean
    disabled?: boolean
    type?: 'button' | 'submit'
    block?: boolean
  }>(),
  { variant: 'default', size: 'md', type: 'button' },
)

const cls = computed(() => {
  const base =
    'inline-flex items-center justify-center gap-1.5 rounded-lg font-medium transition-colors select-none whitespace-nowrap disabled:opacity-50 disabled:cursor-not-allowed border'
  const size =
    props.size === 'xs'
      ? 'text-xs px-2 py-1'
      : props.size === 'sm'
        ? 'text-xs px-2.5 py-1.5'
        : 'text-sm px-3.5 py-2'
  const variants: Record<string, string> = {
    primary: 'text-white border-transparent',
    default: '',
    ghost: 'border-transparent',
    danger: 'text-white border-transparent',
    success: 'text-white border-transparent',
  }
  return [base, size, variants[props.variant], props.block ? 'w-full' : ''].join(' ')
})

const style = computed(() => {
  switch (props.variant) {
    case 'primary':
      return { backgroundColor: 'var(--c-accent)' }
    case 'danger':
      return { backgroundColor: '#dc2626' }
    case 'success':
      return { backgroundColor: '#16a34a' }
    case 'ghost':
      return { color: 'var(--c-text-dim)' }
    default:
      return {
        backgroundColor: 'var(--c-surface-2)',
        borderColor: 'var(--c-border)',
        color: 'var(--c-text)',
      }
  }
})
</script>

<template>
  <button
    :type="props.type"
    :class="[cls, 'dockster-btn']"
    :style="style"
    :disabled="props.disabled || props.loading"
  >
    <Loader2 v-if="props.loading" class="w-3.5 h-3.5 animate-spin" />
    <slot />
  </button>
</template>

<style scoped>
.dockster-btn:hover:not(:disabled) {
  filter: brightness(1.12);
}
.dockster-btn:active:not(:disabled) {
  filter: brightness(0.94);
}
</style>
