import { defineStore } from 'pinia'
import { ref } from 'vue'

export type ToastKind = 'success' | 'error' | 'info' | 'warning'

export interface Toast {
  id: number
  kind: ToastKind
  title: string
  text?: string
}

let seq = 1

export const useToastStore = defineStore('toasts', () => {
  const items = ref<Toast[]>([])

  function push(kind: ToastKind, title: string, text?: string, ttl = 5000): number {
    const id = seq++
    items.value.push({ id, kind, title, text })
    if (ttl > 0) window.setTimeout(() => dismiss(id), ttl)
    return id
  }

  function dismiss(id: number): void {
    const i = items.value.findIndex((t) => t.id === id)
    if (i >= 0) items.value.splice(i, 1)
  }

  const success = (title: string, text?: string) => push('success', title, text)
  const error = (title: string, text?: string) => push('error', title, text, 8000)
  const info = (title: string, text?: string) => push('info', title, text)
  const warning = (title: string, text?: string) => push('warning', title, text)

  return { items, push, dismiss, success, error, info, warning }
})

/** Короткий доступ к тостам вне setup-контекста компонентов. */
export function toast() {
  return useToastStore()
}
