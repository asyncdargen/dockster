import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api } from '@/api'
import type { Stack, StackAction, StackCreatePayload, StackUpdatePayload } from '@/api/types'

export const useStacksStore = defineStore('stacks', () => {
  const items = ref<Stack[]>([])
  const loading = ref(false)

  async function fetchAll(spaceId?: number, silent = false): Promise<Stack[]> {
    if (!silent) loading.value = true
    try {
      const list = (await api.stacks.list(spaceId)) ?? []
      if (spaceId === undefined) {
        items.value = list
      } else {
        // обновляем только стеки этого пространства, остальные оставляем
        const rest = items.value.filter((s) => s.space_id !== spaceId)
        items.value = [...rest, ...list]
      }
      return list
    } finally {
      loading.value = false
    }
  }

  async function create(payload: StackCreatePayload): Promise<Stack> {
    const s = await api.stacks.create(payload)
    items.value = [...items.value.filter((x) => x.id !== s.id), s]
    return s
  }

  async function update(id: number, payload: StackUpdatePayload): Promise<Stack> {
    const s = await api.stacks.update(id, payload)
    const i = items.value.findIndex((x) => x.id === id)
    if (i >= 0) items.value[i] = { ...items.value[i], ...s }
    return s
  }

  async function remove(id: number, purge = false): Promise<void> {
    await api.stacks.remove(id, purge)
    items.value = items.value.filter((x) => x.id !== id)
  }

  async function runAction(
    id: number,
    action: StackAction,
    services?: string[],
  ): Promise<number> {
    const res = await api.stacks.action(id, action, services)
    return res.deployment_id
  }

  function byId(id: number): Stack | undefined {
    return items.value.find((x) => x.id === id)
  }

  function bySpace(spaceId: number): Stack[] {
    return items.value.filter((x) => x.space_id === spaceId)
  }

  return { items, loading, fetchAll, create, update, remove, runAction, byId, bySpace }
})
