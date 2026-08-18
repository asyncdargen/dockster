import { defineStore } from 'pinia'
import { ref } from 'vue'

export interface ConfirmOptions {
  title: string
  text?: string
  confirmLabel?: string
  cancelLabel?: string
  danger?: boolean
  /** Дополнительный чекбокс (например, purge / удалить DNS). */
  checkbox?: { label: string; hint?: string; default?: boolean }
  /** Требовать ввод точного текста для подтверждения. */
  requireText?: string
}

export interface ConfirmResult {
  ok: boolean
  checked: boolean
}

export const useConfirmStore = defineStore('confirm', () => {
  const open = ref(false)
  const options = ref<ConfirmOptions | null>(null)
  const checked = ref(false)
  const typed = ref('')
  let resolver: ((r: ConfirmResult) => void) | null = null

  /** Показывает модалку подтверждения и ждёт ответ пользователя. */
  function ask(opts: ConfirmOptions): Promise<ConfirmResult> {
    options.value = opts
    checked.value = opts.checkbox?.default ?? false
    typed.value = ''
    open.value = true
    return new Promise<ConfirmResult>((resolve) => {
      resolver = resolve
    })
  }

  function respond(ok: boolean): void {
    open.value = false
    const r = { ok, checked: checked.value }
    options.value = null
    resolver?.(r)
    resolver = null
  }

  return { open, options, checked, typed, ask, respond }
})
