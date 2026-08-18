<script setup lang="ts">
import { Loader2 } from 'lucide-vue-next'
defineProps<{ text?: string }>()
</script>

<template>
  <div class="flex items-center justify-center gap-2 py-10 text-sm text-dim">
    <Loader2 class="w-4 h-4 animate-spin" />
    {{ text ?? 'Загрузка…' }}
  </div>
</template>
