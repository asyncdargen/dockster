import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

const KEY = 'dockster.theme'
export type Theme = 'dark' | 'light'

export const useThemeStore = defineStore('theme', () => {
  const stored = (localStorage.getItem(KEY) as Theme | null) ?? 'dark'
  const theme = ref<Theme>(stored === 'light' ? 'light' : 'dark')

  function apply(): void {
    document.documentElement.classList.toggle('dark', theme.value === 'dark')
    document.documentElement.style.colorScheme = theme.value
  }

  function toggle(): void {
    theme.value = theme.value === 'dark' ? 'light' : 'dark'
  }

  watch(theme, (v) => {
    localStorage.setItem(KEY, v)
    apply()
  })
  apply()

  return { theme, toggle }
})
