import { onBeforeUnmount, ref } from 'vue'
import { openSse, type SseConnection, type SseHandlers } from '@/api/sse'

/** SSE-подключение, автоматически закрывающееся при размонтировании компонента. */
export function useSse() {
  const conns = ref<SseConnection[]>([])

  function open(path: string, handlers: SseHandlers): SseConnection {
    const c = openSse(path, handlers)
    conns.value.push(c)
    return c
  }

  function closeAll(): void {
    for (const c of conns.value) c.close()
    conns.value = []
  }

  onBeforeUnmount(closeAll)

  return { open, closeAll }
}
