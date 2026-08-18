import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api } from '@/api'
import type { CFNodeTunnel, CFRoute, CFRoutePayload, CFStatus, CFTunnel, CFZone } from '@/api/types'

export const useCloudflareStore = defineStore('cloudflare', () => {
  const status = ref<CFStatus | null>(null)
  const zones = ref<CFZone[]>([])
  const tunnels = ref<CFTunnel[]>([])
  const routes = ref<CFRoute[]>([])
  const loading = ref(false)

  /** Узлы кластера с состоянием их туннелей. */
  const nodes = computed<CFNodeTunnel[]>(() => status.value?.nodes ?? [])
  /** Узлы, у которых туннель закреплён — только они публикуют домены. */
  const publishingNodes = computed(() => nodes.value.filter((n) => !!n.tunnel_id))

  async function fetchStatus(): Promise<void> {
    status.value = await api.cloudflare.status()
  }

  async function fetchZones(): Promise<void> {
    zones.value = (await api.cloudflare.zones()) ?? []
  }

  async function fetchTunnels(): Promise<void> {
    tunnels.value = (await api.cloudflare.tunnels()) ?? []
  }

  async function fetchRoutes(): Promise<void> {
    routes.value = (await api.cloudflare.routes()) ?? []
  }

  /** Полная загрузка данных страницы; часть запросов может падать в token-режиме. */
  async function fetchAll(): Promise<void> {
    loading.value = true
    try {
      await fetchStatus()
      const jobs: Promise<void>[] = [fetchRoutes().catch(() => {})]
      // Список туннелей нужен и до первого закрепления — там его выбирают для узла.
      if (status.value?.mode === 'api' && status.value.has_token) {
        jobs.push(fetchZones().catch(() => {}), fetchTunnels().catch(() => {}))
      }
      await Promise.all(jobs)
    } finally {
      loading.value = false
    }
  }

  /** Создаёт туннель и закрепляет его за узлом. */
  async function createNodeTunnel(nodeId: number, name: string): Promise<void> {
    status.value = await api.cloudflare.createTunnel(nodeId, name)
    await fetchTunnels().catch(() => {})
  }

  /** Закрепляет за узлом уже существующий туннель. */
  async function selectNodeTunnel(nodeId: number, tunnelId: string): Promise<void> {
    status.value = await api.cloudflare.selectTunnel(tunnelId, nodeId)
    await fetchTunnels().catch(() => {})
  }

  /** Снимает туннель с узла, в Cloudflare туннель остаётся. */
  async function detachNode(nodeId: number): Promise<void> {
    status.value = await api.cloudflare.detachNode(nodeId)
    await fetchTunnels().catch(() => {})
  }

  async function removeTunnel(tunnelId: string): Promise<void> {
    await api.cloudflare.removeTunnel(tunnelId)
    await fetchStatus()
    await fetchTunnels().catch(() => {})
  }

  async function createRoute(payload: CFRoutePayload): Promise<CFRoute> {
    const r = await api.cloudflare.createRoute(payload)
    await fetchRoutes()
    return r
  }

  async function removeRoute(id: number, deleteDns: boolean): Promise<void> {
    await api.cloudflare.removeRoute(id, deleteDns)
    routes.value = routes.value.filter((r) => r.id !== id)
  }

  return {
    status,
    zones,
    tunnels,
    routes,
    loading,
    nodes,
    publishingNodes,
    fetchStatus,
    fetchZones,
    fetchTunnels,
    fetchRoutes,
    fetchAll,
    createNodeTunnel,
    selectNodeTunnel,
    detachNode,
    removeTunnel,
    createRoute,
    removeRoute,
  }
})
