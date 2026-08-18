<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import {
  AlertTriangle,
  CheckCircle2,
  Cloud,
  ExternalLink,
  Globe,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import RouteFormModal from '@/components/cloudflare/RouteFormModal.vue'
import { api, errorMessage } from '@/api'
import type { CFRoute, Stack } from '@/api/types'
import { useCloudflareStore } from '@/stores/cloudflare'
import { useConfirmStore } from '@/stores/confirm'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{ stack: Stack }>()

const cf = useCloudflareStore()
const toasts = useToastStore()
const confirm = useConfirmStore()

const routes = ref<CFRoute[]>([])
const loading = ref(true)
const modal = ref(false)
const removing = ref(0)

const status = computed(() => cf.status)

/** Cloudflare вообще не подключён — публиковать домены пока некуда. */
const cfOff = computed(() => !status.value || !status.value.has_token || status.value.mode === 'off')

/** Узел стека: у локального узла в записи стека может стоять 0. */
const stackNode = computed(() => {
  const list = cf.nodes
  if (!list.length) return null
  const byId = list.find((n) => n.node_id === props.stack.node_id)
  return byId ?? (props.stack.node_id ? null : (list.find((n) => n.local) ?? null))
})

const nodeName = computed(
  () => stackNode.value?.node_name || props.stack.node_name || 'этот сервер',
)

/** Узел стека найден, но туннеля у него нет — домены не поднимутся. */
const nodeSilent = computed(() => !cfOff.value && !!stackNode.value && !stackNode.value.tunnel_id)

const sorted = computed(() => routes.value.slice().sort((a, b) => a.hostname.localeCompare(b.hostname)))

async function load(silent = false): Promise<void> {
  if (!silent) loading.value = true
  try {
    routes.value = (await api.stacks.routes(props.stack.id)) ?? []
  } catch (e) {
    if (!silent) toasts.error('Не удалось загрузить домены стека', errorMessage(e))
  } finally {
    loading.value = false
  }
}

/** Статус нужен ради состояния узла, зоны — ради формы добавления. */
async function loadCloudflare(): Promise<void> {
  try {
    await cf.fetchStatus()
  } catch {
    // страница стека не должна падать из-за Cloudflare
  }
  if (cf.status?.mode === 'api' && cf.status.has_token && !cf.zones.length) {
    await cf.fetchZones().catch(() => {})
  }
}

function refresh(): void {
  void load()
  void loadCloudflare()
}

void load()
void loadCloudflare()

watch(() => props.stack.id, refresh)

async function remove(r: CFRoute): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить домен ${r.hostname}?`,
    text: 'Домен перестанет вести на сервис после применения конфигурации туннеля.',
    danger: true,
    confirmLabel: 'Удалить',
    checkbox: {
      label: 'Удалить DNS-запись в Cloudflare',
      hint: 'CNAME на туннель будет снят с этого домена.',
      default: true,
    },
  })
  if (!res.ok) return
  removing.value = r.id
  try {
    await api.cloudflare.removeRoute(r.id, res.checked)
    toasts.success('Домен удалён', r.hostname)
    await load(true)
    await cf.fetchRoutes().catch(() => {})
  } catch (e) {
    toasts.error('Не удалось удалить домен', errorMessage(e))
  } finally {
    removing.value = 0
  }
}

async function onSaved(): Promise<void> {
  await load(true)
  await cf.fetchStatus().catch(() => {})
}
</script>

<template>
  <BaseCard title="Домены" :subtitle="`${routes.length} шт.`" :padded="false">
    <template #actions>
      <BaseButton size="sm" :loading="loading" @click="refresh">
        <RefreshCw class="w-4 h-4" />
        Обновить
      </BaseButton>
      <BaseButton v-if="!cfOff" variant="primary" size="sm" @click="modal = true">
        <Plus class="w-4 h-4" />
        Добавить домен
      </BaseButton>
    </template>

    <div v-if="cfOff" class="p-4">
      <EmptyState
        title="Cloudflare не подключён"
        text="Домены публикуются через Cloudflare Tunnel — сначала подключите аккаунт Cloudflare."
        :icon="Cloud"
      >
        <RouterLink to="/cloudflare">
          <BaseButton variant="primary" size="sm">Настроить Cloudflare</BaseButton>
        </RouterLink>
      </EmptyState>
    </div>

    <template v-else>
      <div
        v-if="nodeSilent"
        class="m-4 rounded-lg border p-3 flex items-start gap-3"
        style="border-color: rgba(234, 179, 8, 0.4); background-color: rgba(234, 179, 8, 0.08)"
      >
        <AlertTriangle class="w-4 h-4 shrink-0 mt-0.5" style="color: #eab308" />
        <div class="text-xs leading-relaxed min-w-0">
          <p class="font-medium" style="color: var(--c-text)">
            Узел «{{ nodeName }}» ещё не публикует домены — закрепите за ним туннель
          </p>
          <p class="text-dim mt-0.5">
            Стек работает на этом узле, а туннель у каждого узла свой. Пока туннеля нет, домены
            останутся недоступны снаружи.
          </p>
          <RouterLink to="/cloudflare" class="inline-block mt-2">
            <BaseButton size="xs">Настроить туннель узла</BaseButton>
          </RouterLink>
        </div>
      </div>

      <LoadingBlock v-if="loading && !routes.length" />

      <div v-else-if="!sorted.length" class="p-4">
        <EmptyState
          title="Доменов нет"
          text="Привяжите публичный домен к сервису этого стека — трафик пойдёт через туннель узла."
          :icon="Globe"
        >
          <BaseButton variant="primary" size="sm" @click="modal = true">
            <Plus class="w-4 h-4" />
            Добавить домен
          </BaseButton>
        </EmptyState>
      </div>

      <div v-else class="overflow-x-auto">
        <table class="w-full text-xs">
          <thead>
            <tr class="text-left text-faint" style="background-color: var(--c-surface-2)">
              <th class="font-medium px-3 py-2">Домен</th>
              <th class="font-medium px-3 py-2">Сервис</th>
              <th class="font-medium px-3 py-2">Path</th>
              <th class="font-medium px-3 py-2">Target</th>
              <th class="font-medium px-3 py-2">DNS</th>
              <th class="font-medium px-3 py-2 text-right">Действия</th>
            </tr>
          </thead>
          <tbody class="divide-y" style="border-color: var(--c-border)">
            <tr v-for="r in sorted" :key="r.id">
              <td class="px-3 py-2 align-top">
                <a
                  :href="`https://${r.hostname}${r.path}`"
                  target="_blank"
                  rel="noopener"
                  class="inline-flex items-center gap-1 text-sm font-medium hover:underline"
                >
                  {{ r.hostname }}
                  <ExternalLink class="w-3 h-3 text-faint" />
                </a>
                <p v-if="r.zone_name" class="text-faint mt-0.5">{{ r.zone_name }}</p>
              </td>
              <td class="px-3 py-2 align-top whitespace-nowrap">
                <span class="font-mono">{{ r.service }}:{{ r.port }}</span>
                <span class="text-faint ml-1">{{ r.scheme }}</span>
              </td>
              <td class="px-3 py-2 align-top font-mono text-dim">{{ r.path || '/' }}</td>
              <td class="px-3 py-2 align-top font-mono text-dim break-all max-w-[16rem]">
                {{ r.target || '—' }}
              </td>
              <td class="px-3 py-2 align-top">
                <span
                  v-if="r.dns_ok"
                  class="inline-flex items-center gap-1"
                  style="color: #22c55e"
                  title="DNS-запись на месте"
                >
                  <CheckCircle2 class="w-3.5 h-3.5" />
                  ок
                </span>
                <span
                  v-else
                  class="inline-flex items-center gap-1"
                  style="color: #eab308"
                  title="DNS не настроен"
                >
                  <AlertTriangle class="w-3.5 h-3.5" />
                  не настроен
                </span>
              </td>
              <td class="px-3 py-2 align-top">
                <div class="flex items-center gap-1 justify-end">
                  <BaseButton
                    size="xs"
                    variant="danger"
                    :loading="removing === r.id"
                    title="Удалить домен"
                    @click="remove(r)"
                  >
                    <Trash2 class="w-3.5 h-3.5" />
                  </BaseButton>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <RouteFormModal
      v-model="modal"
      :stack-id="stack.id"
      :stack-name="stack.name"
      @saved="onSaved"
    />
  </BaseCard>
</template>
