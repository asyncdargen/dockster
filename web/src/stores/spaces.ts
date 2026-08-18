import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api } from '@/api'
import type { Space, SpacePayload } from '@/api/types'

export const useSpacesStore = defineStore('spaces', () => {
  const items = ref<Space[]>([])
  const loading = ref(false)
  const error = ref('')

  async function fetchAll(silent = false): Promise<void> {
    if (!silent) loading.value = true
    try {
      items.value = (await api.spaces.list()) ?? []
      error.value = ''
    } catch (e) {
      error.value = (e as Error).message
      if (!silent) throw e
    } finally {
      loading.value = false
    }
  }

  async function create(payload: SpacePayload): Promise<Space> {
    const s = await api.spaces.create(payload)
    await fetchAll(true)
    return s
  }

  async function update(id: number, payload: Partial<SpacePayload>): Promise<Space> {
    const s = await api.spaces.update(id, payload)
    const i = items.value.findIndex((x) => x.id === id)
    if (i >= 0) items.value[i] = { ...items.value[i], ...s }
    return s
  }

  async function remove(id: number, purge = false): Promise<void> {
    await api.spaces.remove(id, purge)
    items.value = items.value.filter((x) => x.id !== id)
  }

  function byId(id: number): Space | undefined {
    return items.value.find((x) => x.id === id)
  }

  return { items, loading, error, fetchAll, create, update, remove, byId }
})
