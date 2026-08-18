<script setup lang="ts">
// Фаервол кластера: Dockster держит собственную цепочку iptables и переписывает
// только её — правила пользователя и ufw остаются нетронутыми.
import { computed, onMounted, ref } from 'vue'
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Copy,
  Play,
  Plus,
  Save,
  Trash2,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import MultiSelect from '@/components/ui/MultiSelect.vue'
import { api, errorMessage } from '@/api'
import type {
  ClusterNode,
  FirewallConfig,
  FirewallNodeStatus,
  FirewallPreset,
  FirewallRule,
  NodeFirewall,
} from '@/api/types'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'

const toasts = useToastStore()
const confirm = useConfirmStore()

const loading = ref(true)
const saving = ref(false)
const applying = ref(false)
const cfg = ref<FirewallConfig>({
  enabled: false,
  default_incoming: 'allow',
  auto_bypass: true,
  ssh_port: 22,
  rules: [],
  presets: [],
  nodes: [],
})
const installing = ref(0)
const nodeStates = ref<FirewallNodeStatus[]>([])
const clusterNodes = ref<ClusterNode[]>([])

const previewOpen = ref(false)
const previewText = ref('')
const applyLog = ref<string[]>([])

// Раскрытые редакторы: пресеты по индексу в списке, правила узлов по id узла.
const openPresets = ref<number[]>([])
const openNodeRules = ref<number[]>([])

const nodeOptions = computed(() => [
  { value: 0, label: 'Все узлы' },
  ...clusterNodes.value.map((n) => ({ value: n.id, label: n.name })),
])

/** В список для узла попадают только сохранённые пресеты: у новых ещё нет id. */
const presetOptions = computed(() =>
  cfg.value.presets.filter((p) => p.id > 0).map((p) => ({ value: String(p.id), label: p.name })),
)

/** Бэкенд отдаёт пустые коллекции как null, а шаблон работает с массивами. */
function normalize(c: FirewallConfig): FirewallConfig {
  if (!c.rules) c.rules = []
  if (!c.presets) c.presets = []
  if (!c.nodes) c.nodes = []
  for (const p of c.presets) if (!p.rules) p.rules = []
  for (const n of c.nodes) {
    if (!n.presets) n.presets = []
    if (!n.rules) n.rules = []
  }
  return c
}

async function load(): Promise<void> {
  try {
    const [info, nodes] = await Promise.all([api.firewall.get(), api.nodes.list()])
    cfg.value = normalize(info.config)
    nodeStates.value = info.nodes ?? []
    clusterNodes.value = nodes
  } catch (e) {
    toasts.error('Не удалось загрузить настройки фаервола', errorMessage(e))
  } finally {
    loading.value = false
  }
}

onMounted(load)

/** Настройки узла создаются лениво: пока записи нет, узлом Dockster не управляет. */
function nodeCfg(id: number): NodeFirewall {
  let item = cfg.value.nodes.find((n) => n.node_id === id)
  if (!item) {
    item = {
      node_id: id,
      enabled: false,
      default_incoming: '',
      backend: 'iptables',
      presets: [],
      rules: [],
    }
    cfg.value.nodes.push(item)
  }
  if (!item.presets) item.presets = []
  if (!item.rules) item.rules = []
  return item
}

async function installUfw(id: number, name: string): Promise<void> {
  const r = await confirm.ask({
    title: `Установить ufw на «${name}»?`,
    text:
      'Dockster поставит ufw пакетным менеджером хоста (apt/dnf/apk). Команда выполняется ' +
      'на самой машине с правами root. Существующие правила не меняются.',
    confirmLabel: 'Установить',
  })
  if (!r.ok) return
  installing.value = id
  try {
    const res = await api.firewall.installUfw(id)
    toasts.success('ufw установлен', res.log.trim().split('\n').pop() ?? '')
    await load()
  } catch (e) {
    toasts.error('Не удалось установить ufw', errorMessage(e))
  } finally {
    installing.value = 0
  }
}

function addRule(list: FirewallRule[], nodeId = 0): void {
  list.push({
    id: 0,
    node_id: nodeId,
    action: 'allow',
    proto: 'tcp',
    port: '',
    source: '',
    comment: '',
    disabled: false,
  })
}

function removeRule(list: FirewallRule[], i: number): void {
  list.splice(i, 1)
}

// --- Пресеты ---

function togglePreset(i: number): void {
  openPresets.value = openPresets.value.includes(i)
    ? openPresets.value.filter((x) => x !== i)
    : [...openPresets.value, i]
}

function toggleNodeRules(id: number): void {
  openNodeRules.value = openNodeRules.value.includes(id)
    ? openNodeRules.value.filter((x) => x !== id)
    : [...openNodeRules.value, id]
}

function addPreset(): void {
  cfg.value.presets.push({
    id: 0,
    name: 'Новый пресет',
    description: '',
    default_incoming: '',
    builtin: false,
    rules: [],
  })
  openPresets.value = [...openPresets.value, cfg.value.presets.length - 1]
}

function duplicatePreset(p: FirewallPreset): void {
  cfg.value.presets.push({
    id: 0,
    name: `${p.name} (копия)`,
    description: p.description,
    default_incoming: p.default_incoming,
    builtin: false,
    rules: p.rules.map((r) => ({ ...r, id: 0 })),
  })
}

/** На скольких узлах пресет включён; у несохранённого id ещё нулевой. */
function presetUsage(id: number): number {
  if (!id) return 0
  return cfg.value.nodes.filter((n) => (n.presets ?? []).includes(id)).length
}

async function deletePreset(i: number): Promise<void> {
  const p = cfg.value.presets[i]
  const used = presetUsage(p.id)
  if (p.builtin || used) {
    const r = await confirm.ask({
      title: `Удалить пресет «${p.name}»?`,
      text: p.builtin
        ? 'Это заготовка Dockster. После сохранения она исчезнет из библиотеки, а узлы, ' +
          'где она включена, потеряют её правила.'
        : `Пресет включён на узлах: ${used}. Его правила пропадут с этих узлов.`,
      confirmLabel: 'Удалить',
      danger: true,
    })
    if (!r.ok) return
  }
  cfg.value.presets.splice(i, 1)
  if (p.id) {
    for (const n of cfg.value.nodes) n.presets = (n.presets ?? []).filter((x) => x !== p.id)
  }
  // Индексы раскрытых редакторов сдвинулись вместе со списком.
  openPresets.value = openPresets.value.filter((x) => x !== i).map((x) => (x > i ? x - 1 : x))
}

// --- Узлы ---

function nodePresets(id: number): string[] {
  return (cfg.value.nodes.find((n) => n.node_id === id)?.presets ?? []).map(String)
}

function setNodePresets(id: number, values: string[]): void {
  nodeCfg(id).presets = values.map(Number)
}

/** Та же арифметика, что и на бэкенде: общие правила, затем пресеты, затем личные. */
function ruleCount(id: number): number {
  const active = (list: FirewallRule[]): number => list.filter((r) => !r.disabled).length
  let total = active(cfg.value.rules.filter((r) => r.node_id === 0 || r.node_id === id))
  const n = cfg.value.nodes.find((x) => x.node_id === id)
  if (n) {
    for (const pid of n.presets ?? []) {
      const p = cfg.value.presets.find((x) => x.id === pid)
      if (p) total += active(p.rules ?? [])
    }
    total += active(n.rules ?? [])
  }
  return total
}

async function save(): Promise<void> {
  saving.value = true
  try {
    cfg.value = normalize(await api.firewall.save(cfg.value))
    toasts.success('Правила сохранены', 'Чтобы они начали действовать, нажмите «Применить»')
  } catch (e) {
    toasts.error('Не удалось сохранить', errorMessage(e))
  } finally {
    saving.value = false
  }
}

async function apply(): Promise<void> {
  // Закрыть всё входящее — самый быстрый способ потерять доступ к машине,
  // поэтому подтверждаем отдельно.
  if (cfg.value.enabled && cfg.value.default_incoming === 'deny') {
    const r = await confirm.ask({
      title: 'Закрыть все входящие соединения?',
      text:
        `Останутся открыты только SSH (${cfg.value.ssh_port}), порт агента, ` +
        'разрешённые правила и адреса узлов кластера. Всё остальное будет отброшено.',
      confirmLabel: 'Применить',
      danger: true,
    })
    if (!r.ok) return
  }
  applying.value = true
  applyLog.value = []
  try {
    const res = await api.firewall.apply()
    applyLog.value = res.log ?? []
    nodeStates.value = res.nodes ?? []
    if (res.error) toasts.error('Применено не везде', res.error)
    else toasts.success('Правила применены')
  } catch (e) {
    toasts.error('Не удалось применить', errorMessage(e))
  } finally {
    applying.value = false
  }
}

async function preview(nodeId: number): Promise<void> {
  try {
    const res = await api.firewall.preview(nodeId)
    previewText.value = res.script
    previewOpen.value = true
  } catch (e) {
    toasts.error('Не удалось собрать предпросмотр', errorMessage(e))
  }
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader title="Фаервол" subtitle="Правила доступа на узлах кластера">
      <div class="flex items-center gap-2">
        <BaseButton size="sm" :loading="saving" @click="save">
          <Save class="w-3.5 h-3.5" />
          Сохранить
        </BaseButton>
        <BaseButton variant="primary" size="sm" :loading="applying" @click="apply">
          <Play class="w-3.5 h-3.5" />
          Применить
        </BaseButton>
      </div>
    </PageHeader>

    <LoadingBlock v-if="loading" />

    <template v-else>
      <BaseCard title="Общие настройки">
        <div class="space-y-4">
          <label class="flex items-center gap-2 text-sm cursor-pointer select-none">
            <input v-model="cfg.enabled" type="checkbox" class="accent-indigo-500" />
            Включить управление фаерволом
          </label>
          <p class="text-[11px] text-faint -mt-2">
            Общий выключатель. Дополнительно отметьте узлы в списке ниже — Dockster трогает только
            их. В режиме iptables создаётся цепочка <code class="font-mono">DOCKSTER</code>, которая
            вызывается первой из INPUT; существующие правила и ufw не изменяются. В режиме ufw
            правила добавляются с пометкой <code class="font-mono">dockster</code> и снимаются по
            ней же — чужие правила ufw остаются.
          </p>

          <div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <div>
              <label class="label">Входящие по умолчанию</label>
              <select v-model="cfg.default_incoming" class="field text-xs">
                <option value="allow">разрешать</option>
                <option value="deny">запрещать</option>
              </select>
            </div>
            <div>
              <label class="label">Порт SSH</label>
              <input v-model.number="cfg.ssh_port" type="number" class="field font-mono text-xs" />
              <p class="text-[11px] text-faint mt-1">Никогда не закрывается.</p>
            </div>
            <div class="flex items-end">
              <label class="flex items-center gap-2 text-sm cursor-pointer select-none pb-2">
                <input v-model="cfg.auto_bypass" type="checkbox" class="accent-indigo-500" />
                Пропускать узлы кластера
              </label>
            </div>
          </div>

          <p v-if="cfg.auto_bypass" class="text-[11px] text-faint">
            Адреса агентов, приватная сеть WireGuard и docker-подсети узлов добавляются в
            разрешённые автоматически — мастер и слейвы не потеряют связь друг с другом. Порт
            WireGuard открывается там, где приватная сеть включена.
          </p>

          <div
            v-if="cfg.enabled && cfg.default_incoming === 'deny'"
            class="rounded-lg p-3 flex items-start gap-2 text-xs"
            style="background-color: rgba(245, 158, 11, 0.12)"
          >
            <AlertTriangle class="w-4 h-4 shrink-0 mt-0.5" style="color: #f59e0b" />
            <span>
              Всё, что не разрешено явно, будет отброшено. Проверьте, что нужные порты (в том числе
              80/443, если сайты смотрят наружу) есть в правилах ниже.
            </span>
          </div>
        </div>
      </BaseCard>

      <BaseCard
        title="Пресеты"
        subtitle="Готовые наборы правил, которые включаются на нужных узлах"
        :padded="false"
      >
        <template #actions>
          <BaseButton size="sm" @click="addPreset">
            <Plus class="w-3.5 h-3.5" />
            Новый пресет
          </BaseButton>
        </template>

        <div v-if="cfg.presets.length" class="p-3 space-y-2">
          <div
            v-for="(p, pi) in cfg.presets"
            :key="pi"
            class="rounded-lg p-3"
            style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
          >
            <div class="grid grid-cols-1 lg:grid-cols-12 gap-2 items-end">
              <div class="lg:col-span-3">
                <label class="label text-[11px]">Название</label>
                <input v-model="p.name" class="field text-xs" placeholder="например, веб" />
              </div>
              <div class="lg:col-span-5">
                <label class="label text-[11px]">Описание</label>
                <input
                  v-model="p.description"
                  class="field text-xs"
                  placeholder="для чего этот набор"
                />
              </div>
              <div class="lg:col-span-2">
                <label class="label text-[11px]">Политика</label>
                <select v-model="p.default_incoming" class="field text-xs">
                  <option value="">как есть</option>
                  <option value="allow">разрешать</option>
                  <option value="deny">запрещать</option>
                </select>
              </div>
              <div class="lg:col-span-2 flex items-center justify-end gap-1">
                <BaseButton size="xs" @click="duplicatePreset(p)">
                  <Copy class="w-3.5 h-3.5" />
                  Дублировать
                </BaseButton>
                <button
                  type="button"
                  class="p-1.5 rounded-md shrink-0 hover:opacity-70"
                  style="color: #ef4444"
                  title="Удалить пресет"
                  @click="deletePreset(pi)"
                >
                  <Trash2 class="w-3.5 h-3.5" />
                </button>
              </div>
            </div>

            <div class="mt-2 flex items-center gap-3 flex-wrap">
              <button
                type="button"
                class="inline-flex items-center gap-1 text-xs text-dim hover:opacity-80"
                @click="togglePreset(pi)"
              >
                <component
                  :is="openPresets.includes(pi) ? ChevronDown : ChevronRight"
                  class="w-3.5 h-3.5"
                />
                Правила: {{ p.rules.length }}
              </button>
              <span class="text-[11px] text-faint">применён на узлах: {{ presetUsage(p.id) }}</span>
              <span v-if="p.builtin" class="text-[11px] text-faint">заготовка Dockster</span>
              <span v-if="!p.id" class="text-[11px] text-faint">
                сохраните, чтобы подключать к узлам
              </span>
            </div>

            <div v-if="openPresets.includes(pi)" class="mt-2 space-y-2">
              <div
                v-for="(r, i) in p.rules"
                :key="i"
                class="rounded-lg p-2.5 grid grid-cols-2 lg:grid-cols-12 gap-2 items-end"
                style="background-color: var(--c-surface, rgba(127, 127, 127, 0.06))"
                :style="r.disabled ? { opacity: 0.55 } : {}"
              >
                <div class="lg:col-span-2">
                  <label class="label text-[11px]">Действие</label>
                  <select v-model="r.action" class="field text-xs">
                    <option value="allow">разрешить</option>
                    <option value="deny">запретить</option>
                  </select>
                </div>
                <div class="lg:col-span-2">
                  <label class="label text-[11px]">Протокол</label>
                  <select v-model="r.proto" class="field text-xs">
                    <option value="tcp">tcp</option>
                    <option value="udp">udp</option>
                    <option value="any">оба</option>
                  </select>
                </div>
                <div class="lg:col-span-2">
                  <label class="label text-[11px]">Порт</label>
                  <input
                    v-model="r.port"
                    class="field font-mono text-xs"
                    placeholder="443 или 8000:8010"
                  />
                </div>
                <div class="lg:col-span-3">
                  <label class="label text-[11px]">Источник</label>
                  <input v-model="r.source" class="field font-mono text-xs" placeholder="любой" />
                </div>
                <div class="lg:col-span-3 flex items-center gap-2">
                  <input v-model="r.comment" class="field text-xs flex-1" placeholder="комментарий" />
                  <label class="flex items-center" :title="r.disabled ? 'Включить' : 'Выключить'">
                    <input v-model="r.disabled" type="checkbox" class="accent-indigo-500" />
                  </label>
                  <button
                    type="button"
                    class="p-1.5 rounded-md shrink-0 hover:opacity-70"
                    style="color: #ef4444"
                    title="Удалить правило"
                    @click="removeRule(p.rules, i)"
                  >
                    <Trash2 class="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
              <BaseButton size="xs" @click="addRule(p.rules)">
                <Plus class="w-3.5 h-3.5" />
                Добавить правило
              </BaseButton>
            </div>
          </div>
          <p class="text-[11px] text-faint">
            Пресет не привязан к узлу: один и тот же набор можно включить где угодно. Политика «как
            есть» ничего не навязывает; из включённых пресетов побеждает «запрещать».
          </p>
        </div>
        <p v-else class="text-xs text-faint p-4">
          Пресетов нет. Соберите набор правил один раз и включайте его на нужных узлах.
        </p>
      </BaseCard>

      <BaseCard
        title="Общие правила"
        subtitle="Уровень кластера; точечные наборы удобнее держать пресетами"
        :padded="false"
      >
        <template #actions>
          <BaseButton size="sm" @click="addRule(cfg.rules)">
            <Plus class="w-3.5 h-3.5" />
            Добавить
          </BaseButton>
        </template>

        <div v-if="cfg.rules.length" class="p-3 space-y-2">
          <div
            v-for="(r, i) in cfg.rules"
            :key="i"
            class="rounded-lg p-2.5 grid grid-cols-2 lg:grid-cols-12 gap-2 items-end"
            style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
            :style="r.disabled ? { opacity: 0.55 } : {}"
          >
            <div class="lg:col-span-2">
              <label class="label text-[11px]">Действие</label>
              <select v-model="r.action" class="field text-xs">
                <option value="allow">разрешить</option>
                <option value="deny">запретить</option>
              </select>
            </div>
            <div class="lg:col-span-2">
              <label class="label text-[11px]">Протокол</label>
              <select v-model="r.proto" class="field text-xs">
                <option value="tcp">tcp</option>
                <option value="udp">udp</option>
                <option value="any">оба</option>
              </select>
            </div>
            <div class="lg:col-span-2">
              <label class="label text-[11px]">Порт</label>
              <input v-model="r.port" class="field font-mono text-xs" placeholder="443 или 8000:8010" />
            </div>
            <div class="lg:col-span-2">
              <label class="label text-[11px]">Источник</label>
              <input v-model="r.source" class="field font-mono text-xs" placeholder="любой" />
            </div>
            <div class="lg:col-span-2">
              <label class="label text-[11px]">Узел</label>
              <select v-model.number="r.node_id" class="field text-xs">
                <option v-for="o in nodeOptions" :key="o.value" :value="o.value">
                  {{ o.label }}
                </option>
              </select>
            </div>
            <div class="lg:col-span-2 flex items-center gap-2">
              <input
                v-model="r.comment"
                class="field text-xs flex-1"
                placeholder="комментарий"
              />
              <label class="flex items-center" :title="r.disabled ? 'Включить' : 'Выключить'">
                <input v-model="r.disabled" type="checkbox" class="accent-indigo-500" />
              </label>
              <button
                type="button"
                class="p-1.5 rounded-md shrink-0 hover:opacity-70"
                style="color: #ef4444"
                title="Удалить правило"
                @click="removeRule(cfg.rules, i)"
              >
                <Trash2 class="w-3.5 h-3.5" />
              </button>
            </div>
          </div>
          <p class="text-[11px] text-faint">
            Правила применяются сверху вниз: сначала общие, затем правила пресетов в порядке
            подключения, затем личные правила узла. Пустой порт и пустой источник означают «любой».
            Флажок справа выключает правило, не удаляя его.
          </p>
        </div>
        <p v-else class="text-xs text-faint p-4">
          Правил нет. При включённом фаерволе и политике «разрешать» цепочка ничего не блокирует.
        </p>
      </BaseCard>

      <BaseCard title="Состояние по узлам" :padded="false">
        <div class="p-3 space-y-2">
          <div
            v-for="n in nodeStates"
            :key="n.node_id"
            class="rounded-lg p-3"
            style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
          >
            <div class="flex items-center justify-between gap-3 flex-wrap">
              <div class="min-w-0">
                <p class="text-sm font-medium truncate">{{ n.name }}</p>
                <p class="text-[11px] text-faint">
                  <template v-if="n.error">{{ n.error }}</template>
                  <template v-else-if="n.state?.error">{{ n.state.error }}</template>
                  <template v-else>
                    {{ n.state?.backend }} · {{ n.state?.chain }} · правил
                    {{ n.state?.rules ?? 0 }}
                    <template v-if="n.state?.ufw"> · ufw: {{ n.state.ufw.split('\n')[0] }}</template>
                  </template>
                </p>
              </div>
              <div class="flex items-center gap-2 shrink-0">
                <span
                  class="px-1.5 py-0.5 rounded-md text-[11px]"
                  :style="
                    n.state?.applied
                      ? { backgroundColor: 'rgba(16,185,129,0.15)', color: '#10b981' }
                      : { backgroundColor: 'rgba(127,127,127,0.15)' }
                  "
                >
                  {{ n.state?.applied ? 'активна' : 'не активна' }}
                </span>
                <BaseButton size="xs" @click="preview(n.node_id)">Предпросмотр</BaseButton>
              </div>
            </div>

            <!-- Настройки этого узла: фаервол включается выборочно -->
            <div class="mt-2 flex items-end gap-3 flex-wrap">
              <label class="flex items-center gap-2 text-xs cursor-pointer select-none">
                <input
                  type="checkbox"
                  class="accent-indigo-500"
                  :checked="nodeCfg(n.node_id).enabled"
                  @change="
                    nodeCfg(n.node_id).enabled = ($event.target as HTMLInputElement).checked
                  "
                />
                Управлять этим узлом
              </label>

              <div>
                <label class="label text-[11px]">Бэкенд</label>
                <select
                  class="field text-xs"
                  :value="nodeCfg(n.node_id).backend || 'iptables'"
                  @change="
                    nodeCfg(n.node_id).backend = ($event.target as HTMLSelectElement)
                      .value as NodeFirewall['backend']
                  "
                >
                  <option value="iptables">iptables</option>
                  <option value="ufw">ufw</option>
                </select>
              </div>

              <div>
                <label class="label text-[11px]">Входящие</label>
                <select
                  class="field text-xs"
                  :value="nodeCfg(n.node_id).default_incoming"
                  @change="
                    nodeCfg(n.node_id).default_incoming = ($event.target as HTMLSelectElement)
                      .value as NodeFirewall['default_incoming']
                  "
                >
                  <option value="">из пресетов или общая</option>
                  <option value="allow">разрешать</option>
                  <option value="deny">запрещать</option>
                </select>
              </div>

              <BaseButton
                v-if="nodeCfg(n.node_id).backend === 'ufw'"
                size="xs"
                :loading="installing === n.node_id"
                @click="installUfw(n.node_id, n.name)"
              >
                Установить ufw
              </BaseButton>
            </div>

            <div class="mt-2 grid grid-cols-1 lg:grid-cols-2 gap-3 items-start">
              <div>
                <label class="label text-[11px]">Пресеты узла</label>
                <MultiSelect
                  :model-value="nodePresets(n.node_id)"
                  :options="presetOptions"
                  placeholder="Пресеты не выбраны"
                  @update:model-value="setNodePresets(n.node_id, $event)"
                />
              </div>
              <div class="flex items-center gap-3 flex-wrap lg:pt-6">
                <button
                  type="button"
                  class="inline-flex items-center gap-1 text-xs text-dim hover:opacity-80"
                  @click="toggleNodeRules(n.node_id)"
                >
                  <component
                    :is="openNodeRules.includes(n.node_id) ? ChevronDown : ChevronRight"
                    class="w-3.5 h-3.5"
                  />
                  Правила только этого узла: {{ nodeCfg(n.node_id).rules.length }}
                </button>
                <span class="text-[11px] text-faint">итого правил: {{ ruleCount(n.node_id) }}</span>
              </div>
            </div>

            <div v-if="openNodeRules.includes(n.node_id)" class="mt-2 space-y-2">
              <div
                v-for="(r, i) in nodeCfg(n.node_id).rules"
                :key="i"
                class="rounded-lg p-2.5 grid grid-cols-2 lg:grid-cols-12 gap-2 items-end"
                style="background-color: var(--c-surface, rgba(127, 127, 127, 0.06))"
                :style="r.disabled ? { opacity: 0.55 } : {}"
              >
                <div class="lg:col-span-2">
                  <label class="label text-[11px]">Действие</label>
                  <select v-model="r.action" class="field text-xs">
                    <option value="allow">разрешить</option>
                    <option value="deny">запретить</option>
                  </select>
                </div>
                <div class="lg:col-span-2">
                  <label class="label text-[11px]">Протокол</label>
                  <select v-model="r.proto" class="field text-xs">
                    <option value="tcp">tcp</option>
                    <option value="udp">udp</option>
                    <option value="any">оба</option>
                  </select>
                </div>
                <div class="lg:col-span-2">
                  <label class="label text-[11px]">Порт</label>
                  <input
                    v-model="r.port"
                    class="field font-mono text-xs"
                    placeholder="443 или 8000:8010"
                  />
                </div>
                <div class="lg:col-span-3">
                  <label class="label text-[11px]">Источник</label>
                  <input v-model="r.source" class="field font-mono text-xs" placeholder="любой" />
                </div>
                <div class="lg:col-span-3 flex items-center gap-2">
                  <input v-model="r.comment" class="field text-xs flex-1" placeholder="комментарий" />
                  <label class="flex items-center" :title="r.disabled ? 'Включить' : 'Выключить'">
                    <input v-model="r.disabled" type="checkbox" class="accent-indigo-500" />
                  </label>
                  <button
                    type="button"
                    class="p-1.5 rounded-md shrink-0 hover:opacity-70"
                    style="color: #ef4444"
                    title="Удалить правило"
                    @click="removeRule(nodeCfg(n.node_id).rules, i)"
                  >
                    <Trash2 class="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
              <BaseButton size="xs" @click="addRule(nodeCfg(n.node_id).rules, n.node_id)">
                <Plus class="w-3.5 h-3.5" />
                Добавить правило
              </BaseButton>
            </div>

            <pre
              v-if="n.state?.dump"
              class="mt-2 text-[11px] font-mono overflow-x-auto whitespace-pre text-faint"
              >{{ n.state.dump }}</pre
            >
          </div>
          <p v-if="!nodeStates.length" class="text-xs text-faint">Узлов нет.</p>
        </div>
      </BaseCard>

      <BaseCard v-if="applyLog.length" title="Журнал применения">
        <pre class="text-xs font-mono whitespace-pre-wrap">{{ applyLog.join('\n') }}</pre>
      </BaseCard>
    </template>

    <BaseModal v-model="previewOpen" title="Команды, которые выполнит Dockster" width="46rem">
      <pre class="text-[11px] font-mono overflow-x-auto whitespace-pre">{{ previewText }}</pre>
      <template #footer>
        <BaseButton size="sm" @click="previewOpen = false">Закрыть</BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
