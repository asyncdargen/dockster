<script setup lang="ts">
import { Inbox } from 'lucide-vue-next'
defineProps<{ title: string; text?: string; icon?: unknown }>()
</script>

<template>
  <div class="flex flex-col items-center justify-center text-center py-10 px-4">
    <component :is="icon ?? Inbox" class="w-8 h-8 mb-3" style="color: var(--c-text-faint)" />
    <p class="text-sm font-medium">{{ title }}</p>
    <p v-if="text" class="text-xs text-dim mt-1 max-w-sm">{{ text }}</p>
    <div class="mt-4"><slot /></div>
  </div>
</template>
