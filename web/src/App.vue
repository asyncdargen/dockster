<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import AppShell from '@/components/layout/AppShell.vue'
import ToastHost from '@/components/ui/ToastHost.vue'
import ConfirmHost from '@/components/ui/ConfirmHost.vue'
import { useAuthStore } from '@/stores/auth'
import { useSystemStore } from '@/stores/system'

const route = useRoute()
const auth = useAuthStore()
const system = useSystemStore()

const blank = computed(() => route.meta.layout === 'blank')

onMounted(async () => {
  await auth.fetchState()
  if (auth.authenticated) {
    // информация о системе нужна почти везде (версия в сайдбаре и т.п.)
    try {
      await system.fetchInfo()
    } catch {
      /* не критично */
    }
  }
})
</script>

<template>
  <template v-if="blank">
    <RouterView />
  </template>
  <AppShell v-else>
    <RouterView v-slot="{ Component }">
      <component :is="Component" />
    </RouterView>
  </AppShell>
  <ToastHost />
  <ConfirmHost />
</template>
