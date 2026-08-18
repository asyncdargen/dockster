<script setup lang="ts">
import { computed, ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import {
  Archive,
  Boxes,
  Cloud,
  Database,
  HardDrive,
  LayoutDashboard,
  Layers,
  LogOut,
  Menu,
  Moon,
  Network,
  Server,
  Settings,
  Shield,
  Sun,
  Container,
} from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore } from '@/stores/theme'
import { useSystemStore } from '@/stores/system'

const auth = useAuthStore()
const theme = useThemeStore()
const system = useSystemStore()
const route = useRoute()
const router = useRouter()

const navOpen = ref(false)

const nav = [
  { to: '/', label: 'Обзор', icon: LayoutDashboard, exact: true },
  { to: '/spaces', label: 'Пространства', icon: Boxes },
  { to: '/stacks', label: 'Стеки', icon: Layers },
  { to: '/nodes', label: 'Узлы', icon: Server },
  { to: '/containers', label: 'Контейнеры', icon: Container },
  { to: '/networks', label: 'Сети', icon: Network },
  { to: '/volumes', label: 'Тома', icon: Database },
  { to: '/firewall', label: 'Фаервол', icon: Shield },
  { to: '/images', label: 'Образы', icon: HardDrive },
  { to: '/cloudflare', label: 'Cloudflare', icon: Cloud },
  { to: '/backups', label: 'Резервные копии', icon: Archive },
  { to: '/settings', label: 'Настройки', icon: Settings },
]

function active(item: { to: string; exact?: boolean }): boolean {
  return item.exact ? route.path === item.to : route.path.startsWith(item.to)
}

const version = computed(() => system.info?.dockster_version ?? '')

async function logout(): Promise<void> {
  await auth.logout()
  void router.replace({ name: 'login' })
}
</script>

<template>
  <div class="min-h-screen flex" style="background-color: var(--c-bg)">
    <!-- Боковая навигация -->
    <aside
      class="fixed md:sticky top-0 z-40 h-screen w-60 shrink-0 flex flex-col border-r transition-transform"
      :class="navOpen ? 'translate-x-0' : '-translate-x-full md:translate-x-0'"
      style="background-color: var(--c-surface); border-color: var(--c-border)"
    >
      <div class="flex items-center gap-2 px-4 h-14 border-b" style="border-color: var(--c-border)">
        <div
          class="w-7 h-7 rounded-lg flex items-center justify-center"
          style="background-color: var(--c-accent)"
        >
          <Container class="w-4 h-4 text-white" />
        </div>
        <div class="min-w-0">
          <p class="text-sm font-semibold leading-none">Dockster</p>
          <p v-if="version" class="text-[10px] text-faint mt-0.5">v{{ version }}</p>
        </div>
      </div>

      <nav class="flex-1 overflow-y-auto p-2 space-y-0.5">
        <RouterLink
          v-for="item in nav"
          :key="item.to"
          :to="item.to"
          class="flex items-center gap-2.5 px-2.5 py-2 rounded-lg text-sm transition-colors"
          :style="
            active(item)
              ? { backgroundColor: 'var(--c-accent-soft)', color: 'var(--c-accent)' }
              : { color: 'var(--c-text-dim)' }
          "
          @click="navOpen = false"
        >
          <component :is="item.icon" class="w-4 h-4 shrink-0" />
          <span class="truncate">{{ item.label }}</span>
        </RouterLink>
      </nav>

      <div class="p-2 border-t" style="border-color: var(--c-border)">
        <div class="flex items-center gap-2 px-1.5 py-1.5">
          <div
            class="w-7 h-7 rounded-full flex items-center justify-center text-[11px] font-semibold shrink-0"
            style="background-color: var(--c-surface-2); color: var(--c-text-dim)"
          >
            {{ auth.initials }}
          </div>
          <span class="text-xs truncate flex-1">{{ auth.username || 'admin' }}</span>
          <button
            class="p-1.5 rounded-md text-dim hover:opacity-70"
            :title="theme.theme === 'dark' ? 'Светлая тема' : 'Тёмная тема'"
            @click="theme.toggle()"
          >
            <Sun v-if="theme.theme === 'dark'" class="w-4 h-4" />
            <Moon v-else class="w-4 h-4" />
          </button>
          <button class="p-1.5 rounded-md text-dim hover:opacity-70" title="Выйти" @click="logout">
            <LogOut class="w-4 h-4" />
          </button>
        </div>
      </div>
    </aside>

    <div
      v-if="navOpen"
      class="fixed inset-0 z-30 md:hidden"
      style="background: rgba(0, 0, 0, 0.5)"
      @click="navOpen = false"
    />

    <!-- Контент -->
    <div class="flex-1 min-w-0 flex flex-col">
      <header
        class="md:hidden sticky top-0 z-20 h-14 flex items-center gap-3 px-4 border-b"
        style="background-color: var(--c-surface); border-color: var(--c-border)"
      >
        <button class="p-1.5 rounded-md text-dim" @click="navOpen = true">
          <Menu class="w-5 h-5" />
        </button>
        <span class="text-sm font-semibold">Dockster</span>
      </header>

      <main class="flex-1 min-w-0 p-4 sm:p-6 max-w-[1600px] w-full mx-auto">
        <slot />
      </main>
    </div>
  </div>
</template>
