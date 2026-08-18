<script setup lang="ts">
export interface TabItem {
  key: string
  label: string
  badge?: string | number
}

defineProps<{ tabs: TabItem[]; modelValue: string }>()
const emit = defineEmits<{ 'update:modelValue': [string] }>()
</script>

<template>
  <div class="flex items-center gap-1 border-b overflow-x-auto" style="border-color: var(--c-border)">
    <button
      v-for="t in tabs"
      :key="t.key"
      class="relative px-3 py-2 text-sm whitespace-nowrap transition-colors border-b-2 -mb-px"
      :style="
        modelValue === t.key
          ? { color: 'var(--c-text)', borderColor: 'var(--c-accent)' }
          : { color: 'var(--c-text-dim)', borderColor: 'transparent' }
      "
      @click="emit('update:modelValue', t.key)"
    >
      {{ t.label }}
      <span
        v-if="t.badge !== undefined && t.badge !== ''"
        class="ml-1.5 text-[10px] px-1.5 py-0.5 rounded"
        style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
      >
        {{ t.badge }}
      </span>
    </button>
  </div>
</template>
