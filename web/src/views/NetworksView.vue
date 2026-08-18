<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { AlertTriangle, Info, Network, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import { api, errorMessage } from '@/api'
import type { ClusterNetwork, ClusterNode } from '@/api/types'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { usePolling } from '@/composables/usePolling'

const toasts = useToastStore()
const confirm = useConfirmStore()

const items = ref<ClusterNetwork[]>([])
const nodes = ref<ClusterNode[]>([])
const loading = ref(true)
const removing = ref('')
const applying = ref(false)

// Узел мастера всюду обозначается нулём — так же, как в привязке стеков.
function nodeKey(n: ClusterNode): number {
  return n.local ? 0 : n.id
}

// Выбранный узел; null — показывать все.
const selected = ref<number | null>(null)

const detail = ref<ClusterNetwork | null>(null)

// Форма создания
const createOpen = ref(false)
const saving = ref(false)
const formError = ref('')
const name = ref('')
const driver = ref('bridge')
const subnet = ref('')
const internal = ref(false)
const targetNodes = ref<number[]>([0])
const asCluster = ref(false)

const drivers = ['bridge', 'macvlan']

const visible = computed(() => {
  if (selected.value === null) return items.value
  return items.value.filter((n) =>
    n.nodes.some((x) => x.node_id === selected.value && (x.present || x.in_use || x.planned)),
  )
})

const clusterCount = computed(() => items.value.filter((n) => n.cluster).length)
const warnings = computed(() => items.value.filter((n) => n.warning).length)

// Несколько узлов означают кластерный режим, отказаться от него уже нельзя.
const forcedCluster = computed(() => targetNodes.value.length > 1)

// Встроенные сети docker не создаются и не растягиваются — для них скрываем действия.
const predefined = ['bridge', 'host', 'none']

function isPredefined(n: ClusterNetwork): boolean {
  return predefined.includes(n.name)
}

function containersOf(n: ClusterNetwork): number {
  return n.nodes.reduce((sum, x) => sum + x.containers, 0)
}

function nodesOf(n: ClusterNetwork) {
  if (selected.value === null) return n.nodes
  return n.nodes.filter((x) => x.node_id === selected.value)
}

async function load(): Promise<void> {
  const [overview, list] = await Promise.all([
    api.clusterNetworks.overview(),
    api.nodes.list().catch(() => [] as ClusterNode[]),
  ])
  items.value = overview ?? []
  nodes.value = list ?? []
}

async function reload(): Promise<void> {
  try {
    await load()
  } catch (e) {
    toasts.error('Не удалось загрузить сети', errorMessage(e))
  }
}

function openCreate(): void {
  name.value = ''
  driver.value = 'bridge'
  subnet.value = ''
  internal.value = false
  targetNodes.value = selected.value === null ? [0] : [selected.value]
  asCluster.value = false
  formError.value = ''
  createOpen.value = true
}

function toggleTarget(key: number): void {
  const i = targetNodes.value.indexOf(key)
  if (i >= 0) targetNodes.value.splice(i, 1)
  else targetNodes.value.push(key)
}

async function submit(): Promise<void> {
  const n = name.value.trim()
  if (!n) {
    formError.value = 'Укажите имя сети'
    return
  }
  if (!targetNodes.value.length) {
    formError.value = 'Выберите хотя бы один узел'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    await api.clusterNetworks.create({
      name: n,
      driver: driver.value,
      subnet: subnet.value.trim(),
      internal: internal.value,
      nodes: [...targetNodes.value],
      cluster: asCluster.value || forcedCluster.value,
    })
    toasts.success('Сеть создана', n)
    createOpen.value = false
    await load()
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

async function toggleCluster(n: ClusterNetwork): Promise<void> {
  const keys = n.nodes.filter((x) => x.present || x.in_use).map((x) => x.node_id)
  if (!n.cluster && keys.length < 2) {
    const res = await confirm.ask({
      title: 'Растянуть сеть на кластер?',
      text:
        `Сеть «${n.name}» будет заведена на всех узлах, у каждого со своей подсетью. ` +
        'Контейнеры получат общие имена и связность между машинами.',
      confirmLabel: 'Растянуть',
    })
    if (!res.ok) return
  }
  try {
    const all = n.cluster ? keys : nodes.value.map(nodeKey)
    await api.clusterNetworks.setCluster(n.name, !n.cluster, all)
    toasts.success(n.cluster ? 'Сеть снова локальная' : 'Сеть растянута на кластер', n.name)
    await load()
  } catch (e) {
    toasts.error('Не удалось изменить режим сети', errorMessage(e))
  }
}

async function apply(): Promise<void> {
  applying.value = true
  try {
    const res = await api.clusterNetworks.apply()
    toasts.success('Сети применены', `Сетей ${res.networks}, имён в таблице ${res.records}`)
    await load()
  } catch (e) {
    toasts.error('Не удалось применить сети', errorMessage(e))
  } finally {
    applying.value = false
  }
}

async function remove(n: ClusterNetwork): Promise<void> {
  const where =
    selected.value === null
      ? 'со всех узлов, где она есть'
      : `с узла «${nodeName(selected.value)}»`
  const res = await confirm.ask({
    title: 'Удалить сеть?',
    text: `Сеть «${n.name}» будет удалена ${where}. Действие необратимо.`,
    confirmLabel: 'Удалить',
    danger: true,
    requireText: n.name,
  })
  if (!res.ok) return
  removing.value = n.name
  try {
    await api.clusterNetworks.remove(n.name, selected.value ?? undefined)
    toasts.success('Сеть удалена', n.name)
    if (detail.value?.name === n.name) detail.value = null
    await load()
  } catch (e) {
    toasts.error('Не удалось удалить сеть', errorMessage(e))
  } finally {
    removing.value = ''
  }
}

function nodeName(key: number): string {
  const n = nodes.value.find((x) => nodeKey(x) === key)
  return n?.name ?? `узел ${key}`
}

onMounted(async () => {
  await reload()
  loading.value = false
})

usePolling(load, 10000, false)
</script>

<template>
  <div>
    <PageHeader
      title="Сети"
      :subtitle="`Docker-сети узлов · кластерных ${clusterCount}${warnings ? ` · с предупреждениями ${warnings}` : ''}`"
    >
      <template #actions>
        <BaseButton size="sm" :loading="applying" title="Завести кластерные сети на узлах и обновить таблицу имён" @click="apply">
          <RefreshCw class="w-4 h-4" />
          Применить
        </BaseButton>
        <BaseButton variant="primary" size="sm" @click="openCreate">
          <Plus class="w-4 h-4" />
          Создать сеть
        </BaseButton>
      </template>
    </PageHeader>

    <div v-if="nodes.length > 1" class="flex items-center gap-1 flex-wrap mb-3">
      <button class="node-tab" :class="{ active: selected === null }" @click="selected = null">
        Все узлы
      </button>
      <button
        v-for="n in nodes"
        :key="n.id"
        class="node-tab"
        :class="{ active: selected === nodeKey(n) }"
        @click="selected = nodeKey(n)"
      >
        {{ n.name }}
        <span v-if="n.local" class="text-[10px] text-faint">мастер</span>
      </button>
    </div>

    <LoadingBlock v-if="loading" />

    <div v-else-if="!visible.length" class="card">
      <EmptyState
        title="Сетей нет"
        text="Создайте сеть, чтобы связать между собой контейнеры разных стеков — при желании сразу на нескольких узлах."
        :icon="Network"
      >
        <BaseButton variant="primary" size="sm" @click="openCreate">
          <Plus class="w-4 h-4" />
          Создать сеть
        </BaseButton>
      </EmptyState>
    </div>

    <div v-else class="card overflow-x-auto">
      <table class="w-full text-sm">
        <thead>
          <tr class="text-xs text-dim border-b" style="border-color: var(--c-border)">
            <th class="text-left font-medium px-3 py-2">Имя</th>
            <th class="text-left font-medium px-3 py-2">Режим</th>
            <th class="text-left font-medium px-3 py-2">Узлы и подсети</th>
            <th class="text-right font-medium px-3 py-2">Контейнеров</th>
            <th class="px-3 py-2"></th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="n in visible"
            :key="n.name"
            class="border-b last:border-0 net-row"
            style="border-color: var(--c-border)"
          >
            <td class="px-3 py-2 font-mono text-xs whitespace-nowrap align-top">
              {{ n.name }}
              <p v-if="n.warning" class="flex items-start gap-1 mt-1 text-[11px]" style="color: #eab308">
                <AlertTriangle class="w-3.5 h-3.5 shrink-0 mt-px" />
                <span class="font-sans">{{ n.warning }}</span>
              </p>
            </td>
            <td class="px-3 py-2 align-top">
              <span
                v-if="n.cluster"
                class="text-[10px] px-1.5 py-0.5 rounded border whitespace-nowrap"
                style="color: var(--c-accent); background-color: var(--c-accent-soft); border-color: var(--c-accent-soft)"
              >
                кластерная{{ n.declared ? ' · вручную' : '' }}
              </span>
              <span v-else class="text-xs text-dim">локальная</span>
            </td>
            <td class="px-3 py-2 align-top">
              <div class="flex flex-wrap items-center gap-1">
                <span
                  v-for="x in nodesOf(n)"
                  :key="x.node_id"
                  class="text-[10px] px-1.5 py-0.5 rounded flex items-center gap-1"
                  :style="
                    x.present
                      ? 'background-color: var(--c-surface-2); color: var(--c-text-dim)'
                      : 'background-color: rgba(234, 179, 8, 0.12); color: #eab308'
                  "
                  :title="x.present ? 'сеть заведена' : 'сети на узле ещё нет'"
                >
                  {{ x.node_name }}
                  <span class="font-mono">{{ x.subnet || x.planned || '—' }}</span>
                </span>
              </div>
            </td>
            <td class="px-3 py-2 text-right font-mono text-xs align-top">{{ containersOf(n) }}</td>
            <td class="px-3 py-2 align-top">
              <div class="flex items-center justify-end gap-1">
                <BaseButton size="xs" variant="ghost" title="Подробнее" @click="detail = n">
                  <Info class="w-3.5 h-3.5" />
                </BaseButton>
                <BaseButton
                  v-if="!isPredefined(n)"
                  size="xs"
                  variant="ghost"
                  :title="n.cluster ? 'Сделать сеть локальной' : 'Растянуть сеть на все узлы'"
                  @click="toggleCluster(n)"
                >
                  <Network class="w-3.5 h-3.5" :style="n.cluster ? 'color: var(--c-accent)' : ''" />
                </BaseButton>
                <BaseButton
                  v-if="!isPredefined(n)"
                  size="xs"
                  variant="ghost"
                  :disabled="containersOf(n) > 0"
                  :loading="removing === n.name"
                  :title="containersOf(n) > 0 ? 'сеть используется' : 'Удалить сеть'"
                  @click="remove(n)"
                >
                  <Trash2 class="w-3.5 h-3.5" style="color: #f87171" />
                </BaseButton>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <BaseModal
      :model-value="!!detail"
      :title="detail?.name"
      width="34rem"
      @update:model-value="(v: boolean) => !v && (detail = null)"
    >
      <div v-if="detail" class="space-y-3 text-sm">
        <p v-if="detail.warning" class="text-xs px-2 py-1.5 rounded" style="color: #eab308; background-color: rgba(234, 179, 8, 0.12)">
          {{ detail.warning }}
        </p>
        <p class="text-xs text-dim">
          {{
            detail.cluster
              ? 'Сеть растянута на кластер: на каждом узле своя подсеть, имена сервисов резолвятся между машинами.'
              : 'Обычная сеть одного узла. Как только её попросит второй узел, Dockster растянет её сам.'
          }}
        </p>

        <table class="w-full text-xs">
          <thead>
            <tr class="text-dim border-b" style="border-color: var(--c-border)">
              <th class="text-left font-medium py-1">Узел</th>
              <th class="text-left font-medium py-1">Подсеть</th>
              <th class="text-left font-medium py-1">Резолвер</th>
              <th class="text-right font-medium py-1">Контейнеров</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="x in detail.nodes" :key="x.node_id">
              <td class="py-1">
                {{ x.node_name }}
                <span v-if="!x.present" class="text-faint">· сети нет</span>
                <span v-else-if="x.in_use" class="text-faint">· используется</span>
              </td>
              <td class="py-1 font-mono">{{ x.subnet || '—' }}</td>
              <td class="py-1 font-mono">{{ x.resolver || '—' }}</td>
              <td class="py-1 text-right font-mono">{{ x.containers }}</td>
            </tr>
          </tbody>
        </table>
        <p v-if="detail.nodes.some((x) => x.planned && x.planned !== x.subnet)" class="text-[11px] text-faint">
          Выделенная подсеть применяется при следующем деплое или по кнопке «Применить»: сеть с
          работающими контейнерами docker пересоздать не даст.
        </p>
      </div>

      <template #footer>
        <BaseButton size="sm" @click="detail = null">Закрыть</BaseButton>
      </template>
    </BaseModal>

    <BaseModal v-model="createOpen" title="Новая сеть" width="32rem">
      <div class="space-y-4">
        <div>
          <label class="label">Имя</label>
          <input v-model="name" class="field font-mono" placeholder="dockster_shared" />
        </div>

        <div>
          <label class="label">Узлы</label>
          <div class="flex flex-wrap gap-1">
            <button
              v-for="n in nodes"
              :key="n.id"
              type="button"
              class="node-tab"
              :class="{ active: targetNodes.includes(nodeKey(n)) }"
              @click="toggleTarget(nodeKey(n))"
            >
              {{ n.name }}
            </button>
          </div>
          <p class="text-[11px] text-faint mt-1">
            Два узла и больше — сеть автоматически становится кластерной, подсети Dockster выдаст сам.
          </p>
        </div>

        <div v-if="!forcedCluster && !asCluster" class="grid grid-cols-2 gap-3">
          <div>
            <label class="label">Driver</label>
            <select v-model="driver" class="field">
              <option v-for="d in drivers" :key="d" :value="d">{{ d }}</option>
            </select>
          </div>
          <div>
            <label class="label">Subnet</label>
            <input v-model="subnet" class="field font-mono" placeholder="172.20.0.0/16" />
            <p class="text-[11px] text-faint mt-1">Формат CIDR, необязательно</p>
          </div>
        </div>

        <label v-if="!forcedCluster && !asCluster" class="flex items-center gap-2 text-sm cursor-pointer">
          <input v-model="internal" type="checkbox" class="accent-indigo-500" />
          Internal — без доступа во внешнюю сеть
        </label>

        <label class="flex items-center gap-2 text-sm cursor-pointer">
          <input
            :checked="asCluster || forcedCluster"
            :disabled="forcedCluster"
            type="checkbox"
            class="accent-indigo-500"
            @change="asCluster = ($event.target as HTMLInputElement).checked"
          />
          Кластерная — своя подсеть на каждом узле и общие имена сервисов
        </label>

        <p v-if="formError" class="text-xs" style="color: #f87171">{{ formError }}</p>
      </div>

      <template #footer>
        <BaseButton size="sm" @click="createOpen = false">Отмена</BaseButton>
        <BaseButton size="sm" variant="primary" :loading="saving" @click="submit">Создать</BaseButton>
      </template>
    </BaseModal>
  </div>
</template>

<style scoped>
.net-row:hover {
  background-color: var(--c-surface-2);
}

.node-tab {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  padding: 0.25rem 0.6rem;
  border-radius: 0.375rem;
  border: 1px solid var(--c-border);
  font-size: 0.75rem;
  color: var(--c-text-dim);
  background-color: transparent;
  cursor: pointer;
}

.node-tab:hover {
  background-color: var(--c-surface-2);
}

.node-tab.active {
  color: var(--c-accent);
  border-color: var(--c-accent-soft);
  background-color: var(--c-accent-soft);
}
</style>
