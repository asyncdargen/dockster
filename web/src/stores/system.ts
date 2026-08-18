import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api } from '@/api'
import { openSse, type SseConnection } from '@/api/sse'
import type { Settings, SystemInfo, SystemStats } from '@/api/types'

export interface StatsPoint {
  t: number
  cpu: number
  memUsed: number
  memTotal: number
  running: number
}

const MAX_POINTS = 90

export const useSystemStore = defineStore('system', () => {
  const info = ref<SystemInfo | null>(null)
  const settings = ref<Settings | null>(null)
  const stats = ref<StatsPoint[]>([])
  const last = ref<SystemStats | null>(null)
  const streaming = ref(false)

  let conn: SseConnection | null = null
  let subscribers = 0

  async function fetchInfo(): Promise<void> {
    info.value = await api.system.info()
  }

  async function fetchSettings(): Promise<Settings> {
    settings.value = await api.system.settings()
    return settings.value
  }

  async function saveSettings(payload: Partial<Settings>): Promise<void> {
    settings.value = await api.system.updateSettings(payload)
  }

  /** Подписка на SSE метрик хоста; поток общий, закрывается когда уходит последний подписчик. */
  function subscribeStats(): () => void {
    subscribers++
    if (!conn) {
      conn = openSse(api.system.statsPath(), {
        onOpen: () => (streaming.value = true),
        onError: () => (streaming.value = false),
        onMessage: (d) => handle(d),
        on: {
          data: (d) => handle(d),
        },
      })
    }
    return () => {
      subscribers = Math.max(0, subscribers - 1)
      if (subscribers === 0 && conn) {
        conn.close()
        conn = null
        streaming.value = false
      }
    }
  }

  function handle(d: unknown): void {
    if (!d || typeof d !== 'object') return
    const s = d as SystemStats
    if (typeof s.cpu_percent !== 'number') return
    last.value = s
    stats.value.push({
      t: Date.now(),
      cpu: s.cpu_percent,
      memUsed: s.mem_used,
      memTotal: s.mem_total,
      running: s.containers_running,
    })
    if (stats.value.length > MAX_POINTS) stats.value.splice(0, stats.value.length - MAX_POINTS)
  }

  return {
    info,
    settings,
    stats,
    last,
    streaming,
    fetchInfo,
    fetchSettings,
    saveSettings,
    subscribeStats,
  }
})
