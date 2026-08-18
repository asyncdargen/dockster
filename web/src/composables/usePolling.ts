import { onMounted, onBeforeUnmount } from 'vue'

/**
 * Лёгкий polling: запускается сразу, тикает раз в interval мс,
 * приостанавливается при скрытой вкладке и добирает данные при возврате.
 */
export function usePolling(fn: () => void | Promise<void>, interval = 5000, immediate = true) {
  let timer: number | null = null
  let busy = false

  const tick = async () => {
    if (busy || document.visibilityState !== 'visible') return
    busy = true
    try {
      await fn()
    } catch {
      // ошибки фонового обновления не показываем — они шумят
    } finally {
      busy = false
    }
  }

  const start = () => {
    if (timer !== null) return
    timer = window.setInterval(tick, interval)
  }

  const stop = () => {
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
  }

  const onVisibility = () => {
    if (document.visibilityState === 'visible') {
      void tick()
      start()
    } else {
      stop()
    }
  }

  onMounted(() => {
    if (immediate) void tick()
    start()
    document.addEventListener('visibilitychange', onVisibility)
  })

  onBeforeUnmount(() => {
    stop()
    document.removeEventListener('visibilitychange', onVisibility)
  })

  return { start, stop, tick }
}
