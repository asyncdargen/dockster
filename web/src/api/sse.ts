// Обёртка над EventSource: автопереподключение с backoff и явное закрытие.

import { API_BASE } from './client'

export interface SseHandlers {
  /** Именованные события: log / data / done / error / ping и т.п. */
  on?: Record<string, (data: unknown, raw: string) => void>
  /** Событие без имени (message). */
  onMessage?: (data: unknown, raw: string) => void
  onOpen?: () => void
  /** Ошибка транспорта; вызывается перед попыткой переподключения. */
  onError?: (err: Event) => void
  /** Максимум попыток переподключения (по умолчанию бесконечно). */
  maxRetries?: number
  /** Не переподключаться после события done. */
  closeOnDone?: boolean
}

export interface SseConnection {
  close(): void
  readonly closed: boolean
}

function parse(raw: string): unknown {
  if (!raw) return null
  try {
    return JSON.parse(raw)
  } catch {
    return raw
  }
}

/**
 * Открывает SSE-поток к /api<path>. Возвращает объект с close().
 * Переподключение — с экспоненциальной задержкой 1s → 15s.
 */
export function openSse(path: string, handlers: SseHandlers = {}): SseConnection {
  let es: EventSource | null = null
  let closed = false
  let attempt = 0
  let timer: number | null = null

  const url = path.startsWith('/api') ? path : API_BASE + path

  const cleanup = () => {
    if (es) {
      es.onopen = null
      es.onerror = null
      es.onmessage = null
      es.close()
      es = null
    }
  }

  const connect = () => {
    if (closed) return
    cleanup()
    es = new EventSource(url, { withCredentials: true })

    es.onopen = () => {
      attempt = 0
      handlers.onOpen?.()
    }

    es.onmessage = (ev: MessageEvent<string>) => {
      handlers.onMessage?.(parse(ev.data), ev.data)
    }

    if (handlers.on) {
      for (const [name, fn] of Object.entries(handlers.on)) {
        es.addEventListener(name, (ev) => {
          const raw = (ev as MessageEvent<string>).data ?? ''
          fn(parse(raw), raw)
          if (name === 'done' && handlers.closeOnDone !== false) {
            close()
          }
        })
      }
    }

    es.onerror = (ev) => {
      if (closed) return
      handlers.onError?.(ev)
      // EventSource сам переподключается только при обрыве; при HTTP-ошибке он в CLOSED
      if (es && es.readyState === EventSource.CLOSED) {
        scheduleReconnect()
      }
    }
  }

  const scheduleReconnect = () => {
    if (closed) return
    if (handlers.maxRetries !== undefined && attempt >= handlers.maxRetries) {
      close()
      return
    }
    attempt++
    const delay = Math.min(1000 * 2 ** (attempt - 1), 15000)
    cleanup()
    timer = window.setTimeout(connect, delay)
  }

  const close = () => {
    if (closed) return
    closed = true
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
    cleanup()
  }

  connect()

  return {
    close,
    get closed() {
      return closed
    },
  }
}
