import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api } from '@/api'
import type { AuthState } from '@/api/types'

export const useAuthStore = defineStore('auth', () => {
  const username = ref('')
  const authenticated = ref(false)
  const setupRequired = ref(false)
  const loaded = ref(false)

  function applyState(s: AuthState): void {
    username.value = s.username ?? ''
    authenticated.value = !!s.authenticated
    setupRequired.value = !!s.setup_required
    loaded.value = true
  }

  /** Подтягивает состояние авторизации; безопасно вызывать многократно. */
  async function fetchState(force = false): Promise<void> {
    if (loaded.value && !force) return
    try {
      applyState(await api.auth.state())
    } catch {
      authenticated.value = false
      loaded.value = true
    }
  }

  async function login(user: string, password: string): Promise<void> {
    const res = await api.auth.login(user, password)
    authenticated.value = true
    username.value = res.username ?? user
    setupRequired.value = false
  }

  async function setup(user: string, password: string): Promise<void> {
    await api.auth.setup(user, password)
    // после первичной настройки сразу логинимся
    await login(user, password)
  }

  async function logout(): Promise<void> {
    try {
      await api.auth.logout()
    } finally {
      authenticated.value = false
      username.value = ''
    }
  }

  const initials = computed(() => (username.value || '?').slice(0, 2).toUpperCase())

  return {
    username,
    authenticated,
    setupRequired,
    loaded,
    initials,
    fetchState,
    login,
    setup,
    logout,
  }
})
