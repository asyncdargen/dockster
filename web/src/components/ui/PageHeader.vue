<script setup lang="ts">
defineProps<{ title: string; subtitle?: string }>()
</script>

<template>
  <div class="flex flex-wrap items-start justify-between gap-3 mb-5">
    <div class="min-w-0">
      <div class="flex items-center gap-2 flex-wrap">
        <h1 class="text-xl font-semibold truncate">{{ title }}</h1>
        <slot name="badge" />
      </div>
      <p v-if="subtitle" class="text-sm text-dim mt-1">{{ subtitle }}</p>
      <slot name="meta" />
    </div>
    <div class="flex items-center gap-2 flex-wrap"><slot name="actions" /></div>
  </div>
</template>
