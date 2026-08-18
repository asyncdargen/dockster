<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Container, Loader2, Moon, Sun } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore } from '@/stores/theme'
import { useSystemStore } from '@/stores/system'
import { errorMessage } from '@/api'

const auth = useAuthStore()
const theme = useThemeStore()
const system = useSystemStore()
const router = useRouter()
const route = useRoute()

const username = ref('')
const password = ref('')
const password2 = ref('')
const busy = ref(false)
const error = ref('')
const ready = ref(false)

const setupMode = computed(() => auth.setupRequired)

onMounted(async () => {
  await auth.fetchState(true)
  ready.value = true
  if (auth.authenticated && !auth.setupRequired) void redirect()
})

async function redirect(): Promise<void> {
  const to = typeof route.query.redirect === 'string' ? route.query.redirect : '/'
  try {
    await system.fetchInfo()
  } catch {
    /* информация о системе не критична для входа */
  }
  void router.replace(to)
}

async function submit(): Promise<void> {
  error.value = ''
  if (!username.value.trim() || !password.value) {
    error.value = 'Заполните имя пользователя и пароль'
    return
  }
  if (setupMode.value && password.value !== password2.value) {
    error.value = 'Пароли не совпадают'
    return
  }
  if (setupMode.value && password.value.length < 6) {
    error.value = 'Пароль должен быть не короче 6 символов'
    return
  }

  busy.value = true
  try {
    if (setupMode.value) await auth.setup(username.value.trim(), password.value)
    else await auth.login(username.value.trim(), password.value)
    await redirect()
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div
    class="min-h-screen flex items-center justify-center p-4"
    style="background-color: var(--c-bg)"
  >
    <button
      class="fixed top-4 right-4 p-2 rounded-lg text-dim hover:opacity-70"
      :title="theme.theme === 'dark' ? 'Светлая тема' : 'Тёмная тема'"
      @click="theme.toggle()"
    >
      <Sun v-if="theme.theme === 'dark'" class="w-4 h-4" />
      <Moon v-else class="w-4 h-4" />
    </button>

    <div class="w-full max-w-sm">
      <div class="flex flex-col items-center mb-6">
        <div
          class="w-11 h-11 rounded-xl flex items-center justify-center mb-3"
          style="background-color: var(--c-accent)"
        >
          <Container class="w-6 h-6 text-white" />
        </div>
        <h1 class="text-lg font-semibold">Dockster</h1>
        <p class="text-xs text-dim mt-1">
          {{ setupMode ? 'Первичная настройка' : 'Оркестратор Docker Compose' }}
        </p>
      </div>

      <form class="card p-5 space-y-4" @submit.prevent="submit">
        <div v-if="!ready" class="flex justify-center py-6 text-dim">
          <Loader2 class="w-5 h-5 animate-spin" />
        </div>

        <template v-else>
          <p v-if="setupMode" class="text-xs text-dim">
            Пользователей ещё нет — создайте администратора. Эти данные понадобятся для входа.
          </p>

          <div>
            <label class="label">Имя пользователя</label>
            <input
              v-model="username"
              class="field"
              autocomplete="username"
              autofocus
              placeholder="admin"
            />
          </div>

          <div>
            <label class="label">Пароль</label>
            <input
              v-model="password"
              class="field"
              type="password"
              :autocomplete="setupMode ? 'new-password' : 'current-password'"
              placeholder="••••••••"
            />
          </div>

          <div v-if="setupMode">
            <label class="label">Повторите пароль</label>
            <input
              v-model="password2"
              class="field"
              type="password"
              autocomplete="new-password"
              placeholder="••••••••"
            />
          </div>

          <p v-if="error" class="text-xs" style="color: #f87171">{{ error }}</p>

          <BaseButton type="submit" variant="primary" block :loading="busy">
            {{ setupMode ? 'Создать администратора' : 'Войти' }}
          </BaseButton>
        </template>
      </form>
    </div>
  </div>
</template>
