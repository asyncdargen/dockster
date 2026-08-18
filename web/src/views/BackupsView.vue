<script setup lang="ts">
// Резервные копии: назначения (SFTP, S3, каталог), их расписание и очистка,
// список готовых копий и откат на любую из них.
import { computed, onMounted, ref } from 'vue'
import {
  Archive,
  CheckCircle2,
  Database,
  FolderOpen,
  HardDriveDownload,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Server,
  Trash2,
  Cloud,
} from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import LogViewer from '@/components/ui/LogViewer.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { api, errorMessage } from '@/api'
import type {
  BackupArtifact,
  BackupArtifacts,
  BackupDest,
  BackupDestPayload,
  BackupDestType,
  BackupRun,
} from '@/api/types'
import { useSse } from '@/composables/useSse'
import { usePolling } from '@/composables/usePolling'
import { useConfirmStore } from '@/stores/confirm'
import { useToastStore } from '@/stores/toasts'
import { formatBytes, formatDate, formatRelative } from '@/utils/format'

const confirm = useConfirmStore()
const toasts = useToastStore()
const sse = useSse()

const dests = ref<BackupDest[]>([])
const groups = ref<BackupArtifacts[]>([])
const runs = ref<BackupRun[]>([])
const loading = ref(true)
const error = ref('')
const busy = ref(0)
const filterDest = ref(0)

// Лог прогона: и снятие копии, и восстановление показываются одним окном.
const logOpen = ref(false)
const logTitle = ref('')
const logLines = ref<string[]>([])
const logDone = ref(false)

const typeLabels: Record<BackupDestType, string> = {
  sftp: 'SSH / SFTP',
  s3: 'S3',
  local: 'Каталог на мастере',
}

const typeIcons: Record<BackupDestType, unknown> = {
  sftp: Server,
  s3: Cloud,
  local: FolderOpen,
}

async function load(): Promise<void> {
  try {
    const [d, r] = await Promise.all([api.backups.destinations(), api.backups.runs({ limit: 20 })])
    dests.value = d ?? []
    runs.value = r ?? []
    error.value = ''
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

// Список копий тянем отдельно: хранилища отвечают медленно, а карточки нужны сразу.
async function loadArtifacts(): Promise<void> {
  try {
    groups.value = (await api.backups.artifacts(filterDest.value || undefined)) ?? []
  } catch (e) {
    toasts.error('Не удалось получить список копий', errorMessage(e))
  }
}

usePolling(load, 15_000)
// Хранилища опрашиваем один раз при открытии страницы и по кнопке: ответ идёт
// по сети и в цикл опроса ему не место.
onMounted(loadArtifacts)

const artifactRows = computed(() => {
  const rows: (BackupArtifact & { destId: number; destName: string })[] = []
  for (const g of groups.value) {
    for (const a of g.items) rows.push({ ...a, destId: g.dest_id, destName: g.dest_name })
  }
  return rows.sort((a, b) => (a.created_at < b.created_at ? 1 : -1))
})

const failedGroups = computed(() => groups.value.filter((g) => g.error))
const totalSize = computed(() => artifactRows.value.reduce((sum, a) => sum + a.size, 0))

// ---------------------------------------------------------------- форма назначения

const formOpen = ref(false)
const editing = ref<BackupDest | null>(null)
const saving = ref(false)
const formError = ref('')

const form = ref<BackupDestPayload>(blankForm())

function blankForm(): BackupDestPayload {
  return {
    name: '',
    type: 'sftp',
    enabled: true,
    include_config: true,
    include_volumes: true,
    schedule: '1d',
    keep_days: 30,
    keep_count: 10,
    host: '',
    port: 22,
    user: '',
    password: '',
    private_key: '',
    dir: '',
    endpoint: '',
    bucket: '',
    region: '',
    access_key: '',
    secret_key: '',
    prefix: '',
    path_style: false,
  }
}

function openCreate(): void {
  editing.value = null
  form.value = blankForm()
  formError.value = ''
  formOpen.value = true
}

/**
 * Настройки назначения в виде формы. Сервер заменяет запись целиком, поэтому
 * отправлять нужно все поля; секреты он не отдаёт — пустые значения означают
 * «оставить сохранённые».
 */
function payloadFrom(d: BackupDest): BackupDestPayload {
  return {
    name: d.name,
    type: d.type,
    enabled: d.enabled,
    include_config: d.include_config,
    include_volumes: d.include_volumes,
    schedule: d.schedule,
    keep_days: d.keep_days,
    keep_count: d.keep_count,
    host: d.spec.host ?? '',
    port: d.spec.port || 22,
    user: d.spec.user ?? '',
    password: '',
    private_key: '',
    dir: d.spec.dir ?? '',
    endpoint: d.spec.endpoint ?? '',
    bucket: d.spec.bucket ?? '',
    region: d.spec.region ?? '',
    access_key: d.spec.access_key ?? '',
    secret_key: '',
    prefix: d.spec.prefix ?? '',
    path_style: d.spec.path_style ?? false,
  }
}

function openEdit(d: BackupDest): void {
  editing.value = d
  form.value = payloadFrom(d)
  formError.value = ''
  formOpen.value = true
}

async function save(): Promise<void> {
  saving.value = true
  formError.value = ''
  try {
    if (editing.value) {
      await api.backups.update(editing.value.id, form.value)
      toasts.success('Назначение сохранено')
    } else {
      await api.backups.create(form.value)
      toasts.success('Назначение добавлено')
    }
    formOpen.value = false
    await load()
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

async function toggle(d: BackupDest): Promise<void> {
  try {
    await api.backups.update(d.id, { ...payloadFrom(d), enabled: !d.enabled })
    await load()
  } catch (e) {
    toasts.error('Не удалось переключить назначение', errorMessage(e))
  }
}

async function remove(d: BackupDest): Promise<void> {
  const r = await confirm.ask({
    title: `Удалить назначение «${d.name}»?`,
    text: 'Настройки и история прогонов будут удалены. Сами копии в хранилище останутся на месте.',
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!r.ok) return
  try {
    await api.backups.remove(d.id)
    toasts.success('Назначение удалено')
    await load()
    await loadArtifacts()
  } catch (e) {
    toasts.error('Не удалось удалить назначение', errorMessage(e))
  }
}

async function check(d: BackupDest): Promise<void> {
  busy.value = d.id
  try {
    const res = await api.backups.check(d.id)
    if (res.ok) toasts.success(`${d.name}: хранилище доступно`)
    else toasts.error(`${d.name}: нет доступа`, res.error)
  } catch (e) {
    toasts.error('Проверка не удалась', errorMessage(e))
  } finally {
    busy.value = 0
  }
}

// ---------------------------------------------------------------- прогоны

function watchRun(runId: number, title: string): void {
  logTitle.value = title
  logLines.value = []
  logDone.value = false
  logOpen.value = true
  sse.open(api.backups.runStreamPath(runId), {
    on: {
      log: (data) => {
        const line = (data as { line?: string })?.line
        if (line !== undefined) logLines.value.push(line)
      },
      done: (data) => {
        logDone.value = true
        const status = (data as { status?: string })?.status
        if (status === 'success') toasts.success(`${title}: готово`)
        else toasts.error(`${title}: ошибка`, (data as { error?: string })?.error)
        void load()
        void loadArtifacts()
      },
    },
  })
}

async function runNow(d: BackupDest): Promise<void> {
  busy.value = d.id
  try {
    const res = await api.backups.run(d.id)
    watchRun(res.run_id, `Копия «${d.name}»`)
    await load()
  } catch (e) {
    toasts.error('Не удалось запустить копирование', errorMessage(e))
  } finally {
    busy.value = 0
  }
}

async function openRunLog(run: BackupRun): Promise<void> {
  const title = run.kind === 'restore' ? 'Восстановление' : `Копия «${run.dest_name ?? ''}»`
  if (run.status === 'running') {
    watchRun(run.id, title)
    return
  }
  try {
    const full = await api.backups.getRun(run.id)
    logTitle.value = title
    logLines.value = full.log ? full.log.replace(/\n$/, '').split('\n') : []
    logDone.value = true
    logOpen.value = true
  } catch (e) {
    toasts.error('Не удалось получить лог', errorMessage(e))
  }
}

// ---------------------------------------------------------------- восстановление

async function restore(a: BackupArtifact & { destId: number; destName: string }): Promise<void> {
  const r = await confirm.ask({
    title: 'Откатиться на эту копию?',
    text:
      `Копия ${a.name} от ${formatDate(a.created_at)} (${formatBytes(a.size)}).\n\n` +
      'Текущая база и каталоги стеков будут заменены содержимым копии, тома — распакованы поверх нынешних. ' +
      'Стеки, чьи тома есть в копии, будут остановлены. Перед началом Dockster снимет защитную копию текущей конфигурации, ' +
      'а после подмены базы перезапустит панель.',
    confirmLabel: 'Восстановить',
    danger: true,
    requireText: 'восстановить',
    checkbox: { label: 'Не останавливать стеки', hint: 'Распаковка под работающей записью может испортить данные' },
  })
  if (!r.ok) return
  try {
    const res = await api.backups.restore({
      dest_id: a.destId,
      artifact: a.name,
      keep_stacks: r.checked,
    })
    watchRun(res.run_id, 'Восстановление')
    await load()
  } catch (e) {
    toasts.error('Не удалось запустить восстановление', errorMessage(e))
  }
}

async function removeArtifact(a: BackupArtifact & { destId: number }): Promise<void> {
  const r = await confirm.ask({
    title: `Удалить копию ${a.name}?`,
    text: 'Файл будет удалён из хранилища безвозвратно.',
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!r.ok) return
  try {
    await api.backups.removeArtifact(a.destId, a.name)
    await loadArtifacts()
  } catch (e) {
    toasts.error('Не удалось удалить копию', errorMessage(e))
  }
}

function contents(d: BackupDest): string {
  const parts: string[] = []
  if (d.include_config) parts.push('конфигурация')
  if (d.include_volumes) parts.push('тома')
  return parts.join(' + ') || '—'
}

function retention(d: BackupDest): string {
  const parts: string[] = []
  if (d.keep_count > 0) parts.push(`не больше ${d.keep_count} шт`)
  if (d.keep_days > 0) parts.push(`не старше ${d.keep_days} дн`)
  return parts.join(', ') || 'не чистить'
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader
      title="Резервные копии"
      subtitle="Конфигурация и тома стеков — на SSH-машину, в S3 или в каталог рядом"
    >
      <template #actions>
        <BaseButton size="sm" @click="load(); loadArtifacts()">
          <RefreshCw class="w-3.5 h-3.5" />
          Обновить
        </BaseButton>
        <BaseButton variant="primary" size="sm" @click="openCreate">
          <Plus class="w-3.5 h-3.5" />
          Добавить назначение
        </BaseButton>
      </template>
    </PageHeader>

    <div v-if="error" class="card p-4 text-sm" style="color: #f87171">{{ error }}</div>

    <LoadingBlock v-if="loading" text="Загружаем назначения…" />

    <template v-else>
      <!-- Назначения -->
      <div v-if="dests.length" class="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        <BaseCard v-for="d in dests" :key="d.id">
          <div class="flex items-start justify-between gap-3">
            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <component :is="typeIcons[d.type]" class="w-4 h-4 shrink-0" style="color: var(--c-accent)" />
                <h3 class="text-sm font-semibold truncate">{{ d.name }}</h3>
                <StatusBadge
                  v-if="d.running"
                  status="running"
                  label="идёт копия"
                  size="xs"
                />
                <StatusBadge
                  v-else-if="!d.enabled"
                  status="stopped"
                  label="выключено"
                  size="xs"
                />
                <StatusBadge
                  v-else-if="d.last_status"
                  :status="d.last_status"
                  size="xs"
                />
              </div>
              <p class="text-xs text-dim mt-1">{{ typeLabels[d.type] }}</p>
              <p class="text-[11px] text-faint font-mono break-all mt-0.5">{{ d.target }}</p>
            </div>
            <label class="flex items-center gap-1.5 text-[11px] text-dim cursor-pointer shrink-0">
              <input
                type="checkbox"
                class="accent-indigo-500"
                :checked="d.enabled"
                @change="toggle(d)"
              />
              вкл
            </label>
          </div>

          <dl class="mt-3 space-y-1 text-xs">
            <div class="flex justify-between gap-2">
              <dt class="text-dim">Содержимое</dt>
              <dd class="text-right">{{ contents(d) }}</dd>
            </div>
            <div class="flex justify-between gap-2">
              <dt class="text-dim">Расписание</dt>
              <dd class="text-right">{{ d.schedule_human }}</dd>
            </div>
            <div class="flex justify-between gap-2">
              <dt class="text-dim">Очистка</dt>
              <dd class="text-right">{{ retention(d) }}</dd>
            </div>
            <div class="flex justify-between gap-2">
              <dt class="text-dim">Последний прогон</dt>
              <dd class="text-right">{{ formatRelative(d.last_run_at) }}</dd>
            </div>
            <div v-if="d.next_run_at" class="flex justify-between gap-2">
              <dt class="text-dim">Следующий</dt>
              <dd class="text-right">{{ formatDate(d.next_run_at) }}</dd>
            </div>
          </dl>

          <p v-if="d.last_error" class="mt-2 text-[11px] break-words" style="color: #f87171">
            {{ d.last_error }}
          </p>

          <div class="flex items-center gap-2 mt-3 flex-wrap">
            <BaseButton size="xs" variant="primary" :loading="busy === d.id" @click="runNow(d)">
              <Play class="w-3 h-3" />
              Запустить
            </BaseButton>
            <BaseButton size="xs" :loading="busy === d.id" @click="check(d)">
              <CheckCircle2 class="w-3 h-3" />
              Проверить
            </BaseButton>
            <BaseButton size="xs" @click="openEdit(d)">
              <Pencil class="w-3 h-3" />
              Изменить
            </BaseButton>
            <button
              type="button"
              class="p-1.5 rounded-md hover:opacity-70 ml-auto"
              style="color: #ef4444"
              title="Удалить назначение"
              @click="remove(d)"
            >
              <Trash2 class="w-3.5 h-3.5" />
            </button>
          </div>
        </BaseCard>
      </div>

      <div v-else class="card">
        <EmptyState
          title="Назначений нет"
          text="Добавьте место, куда складывать копии: машину по SSH, бакет S3 или каталог на мастере."
          :icon="Archive"
        >
          <BaseButton variant="primary" size="sm" @click="openCreate">
            <Plus class="w-3.5 h-3.5" />
            Добавить назначение
          </BaseButton>
        </EmptyState>
      </div>

      <!-- Копии -->
      <BaseCard title="Копии" :subtitle="artifactRows.length ? `${artifactRows.length} шт, ${formatBytes(totalSize)}` : undefined" :padded="false">
        <template #actions>
          <select v-model.number="filterDest" class="field text-xs py-1 w-48" @change="loadArtifacts">
            <option :value="0">Все назначения</option>
            <option v-for="d in dests" :key="d.id" :value="d.id">{{ d.name }}</option>
          </select>
          <BaseButton size="xs" @click="loadArtifacts">
            <RefreshCw class="w-3 h-3" />
            Показать
          </BaseButton>
        </template>

        <div v-if="failedGroups.length" class="px-4 pt-3 space-y-1">
          <p v-for="g in failedGroups" :key="g.dest_id" class="text-xs" style="color: #f87171">
            {{ g.dest_name }}: {{ g.error }}
          </p>
        </div>

        <div v-if="artifactRows.length" class="overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-dim">
                <th class="px-4 py-2.5 font-medium">Дата</th>
                <th class="px-4 py-2.5 font-medium">Назначение</th>
                <th class="px-4 py-2.5 font-medium">Файл</th>
                <th class="px-4 py-2.5 font-medium">Вес</th>
                <th class="px-4 py-2.5"></th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="a in artifactRows"
                :key="a.destId + a.name"
                class="border-t"
                style="border-color: var(--c-border)"
              >
                <td class="px-4 py-2.5 whitespace-nowrap">{{ formatDate(a.created_at) }}</td>
                <td class="px-4 py-2.5 text-xs">{{ a.destName }}</td>
                <td class="px-4 py-2.5 font-mono text-xs break-all">{{ a.name }}</td>
                <td class="px-4 py-2.5 text-xs text-dim whitespace-nowrap">{{ formatBytes(a.size) }}</td>
                <td class="px-4 py-2.5 text-right whitespace-nowrap">
                  <BaseButton size="xs" @click="restore(a)">
                    <HardDriveDownload class="w-3 h-3" />
                    Откатиться
                  </BaseButton>
                  <button
                    type="button"
                    class="p-1.5 rounded-md hover:opacity-70 ml-1 align-middle"
                    style="color: #ef4444"
                    title="Удалить копию"
                    @click="removeArtifact(a)"
                  >
                    <Trash2 class="w-3.5 h-3.5" />
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <div v-else class="p-2">
          <EmptyState
            title="Копий пока нет"
            text="Нажмите «Показать», чтобы опросить хранилища, либо запустите копирование вручную."
            :icon="Database"
          />
        </div>
      </BaseCard>

      <!-- История прогонов -->
      <BaseCard v-if="runs.length" title="Последние прогоны" :padded="false">
        <div class="overflow-x-auto">
          <table class="w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-dim">
                <th class="px-4 py-2.5 font-medium">Начало</th>
                <th class="px-4 py-2.5 font-medium">Назначение</th>
                <th class="px-4 py-2.5 font-medium">Тип</th>
                <th class="px-4 py-2.5 font-medium">Состав</th>
                <th class="px-4 py-2.5 font-medium">Статус</th>
                <th class="px-4 py-2.5"></th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="r in runs"
                :key="r.id"
                class="border-t cursor-pointer"
                style="border-color: var(--c-border)"
                @click="openRunLog(r)"
              >
                <td class="px-4 py-2.5 whitespace-nowrap">{{ formatDate(r.started_at) }}</td>
                <td class="px-4 py-2.5 text-xs">{{ r.dest_name }}</td>
                <td class="px-4 py-2.5 text-xs text-dim">
                  {{ r.kind === 'restore' ? 'восстановление' : r.kind === 'scheduled' ? 'по расписанию' : 'вручную' }}
                </td>
                <td class="px-4 py-2.5 text-xs text-dim">
                  <span v-if="r.config">конфигурация</span>
                  <span v-if="r.config && r.volumes">, </span>
                  <span v-if="r.volumes">томов: {{ r.volumes }}</span>
                  <span v-if="r.size" class="text-faint"> · {{ formatBytes(r.size) }}</span>
                </td>
                <td class="px-4 py-2.5"><StatusBadge :status="r.status" size="xs" /></td>
                <td class="px-4 py-2.5 text-right text-xs text-faint">лог</td>
              </tr>
            </tbody>
          </table>
        </div>
      </BaseCard>
    </template>

    <!-- Форма назначения -->
    <BaseModal v-model="formOpen" :title="editing ? 'Назначение' : 'Новое назначение'" width="36rem">
      <div class="space-y-3">
        <div class="grid sm:grid-cols-2 gap-3">
          <div>
            <label class="label">Название</label>
            <input v-model="form.name" class="field text-sm" placeholder="Резерв на домашнем сервере" />
          </div>
          <div>
            <label class="label">Тип</label>
            <select v-model="form.type" class="field text-sm" :disabled="!!editing">
              <option value="sftp">SSH / SFTP</option>
              <option value="s3">S3 (в том числе minio)</option>
              <option value="local">Каталог на мастере</option>
            </select>
          </div>
        </div>

        <!-- SSH -->
        <template v-if="form.type === 'sftp'">
          <div class="grid sm:grid-cols-3 gap-3">
            <div class="sm:col-span-2">
              <label class="label">Хост</label>
              <input v-model="form.host" class="field text-sm font-mono" placeholder="backup.example.com" />
            </div>
            <div>
              <label class="label">Порт</label>
              <input v-model.number="form.port" type="number" class="field text-sm" />
            </div>
          </div>
          <div class="grid sm:grid-cols-2 gap-3">
            <div>
              <label class="label">Пользователь</label>
              <input v-model="form.user" class="field text-sm font-mono" placeholder="backup" />
            </div>
            <div>
              <label class="label">Каталог</label>
              <input v-model="form.dir" class="field text-sm font-mono" placeholder="/srv/dockster-backups" />
            </div>
          </div>
          <div>
            <label class="label">
              Пароль
              <span v-if="editing?.has_password" class="text-faint">(сохранён, оставьте пустым)</span>
            </label>
            <input v-model="form.password" type="password" class="field text-sm" autocomplete="new-password" />
          </div>
          <div>
            <label class="label">
              Приватный ключ
              <span v-if="editing?.has_private_key" class="text-faint">(сохранён, оставьте пустым)</span>
            </label>
            <textarea
              v-model="form.private_key"
              class="field text-xs font-mono h-24"
              placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
            />
          </div>
        </template>

        <!-- S3 -->
        <template v-else-if="form.type === 's3'">
          <div class="grid sm:grid-cols-2 gap-3">
            <div>
              <label class="label">Endpoint</label>
              <input
                v-model="form.endpoint"
                class="field text-sm font-mono"
                placeholder="https://s3.eu-central-1.amazonaws.com"
              />
            </div>
            <div>
              <label class="label">Регион</label>
              <input v-model="form.region" class="field text-sm font-mono" placeholder="eu-central-1" />
            </div>
          </div>
          <div class="grid sm:grid-cols-2 gap-3">
            <div>
              <label class="label">Bucket</label>
              <input v-model="form.bucket" class="field text-sm font-mono" placeholder="dockster" />
            </div>
            <div>
              <label class="label">Префикс</label>
              <input v-model="form.prefix" class="field text-sm font-mono" placeholder="backups" />
            </div>
          </div>
          <div class="grid sm:grid-cols-2 gap-3">
            <div>
              <label class="label">Access key</label>
              <input v-model="form.access_key" class="field text-sm font-mono" />
            </div>
            <div>
              <label class="label">
                Secret key
                <span v-if="editing?.has_secret_key" class="text-faint">(сохранён)</span>
              </label>
              <input v-model="form.secret_key" type="password" class="field text-sm font-mono" autocomplete="new-password" />
            </div>
          </div>
          <label class="flex items-center gap-2 text-sm cursor-pointer">
            <input v-model="form.path_style" type="checkbox" class="accent-indigo-500" />
            Адресация path-style (нужна minio и большинству совместимых хранилищ)
          </label>
        </template>

        <!-- Локальный каталог -->
        <template v-else>
          <div>
            <label class="label">Каталог на машине мастера</label>
            <input v-model="form.dir" class="field text-sm font-mono" placeholder="/data/backups" />
            <p class="text-[11px] text-faint mt-1">
              Полезен, когда каталог примонтирован с сетевого диска: копия остаётся вне контейнера.
            </p>
          </div>
        </template>

        <div class="grid sm:grid-cols-2 gap-3 pt-1">
          <div>
            <label class="label">Расписание</label>
            <input v-model="form.schedule" class="field text-sm font-mono" placeholder="1d или 0 3 * * *" />
            <p class="text-[11px] text-faint mt-1">Интервал (30m, 6h, 1d) либо cron из пяти полей. Пусто — только вручную.</p>
          </div>
          <div class="grid grid-cols-2 gap-3">
            <div>
              <label class="label">Хранить, шт</label>
              <input v-model.number="form.keep_count" type="number" min="0" class="field text-sm" />
            </div>
            <div>
              <label class="label">Хранить, дней</label>
              <input v-model.number="form.keep_days" type="number" min="0" class="field text-sm" />
            </div>
          </div>
        </div>

        <div class="flex flex-wrap gap-4 pt-1">
          <label class="flex items-center gap-2 text-sm cursor-pointer">
            <input v-model="form.include_config" type="checkbox" class="accent-indigo-500" />
            Конфигурация (база и каталоги стеков)
          </label>
          <label class="flex items-center gap-2 text-sm cursor-pointer">
            <input v-model="form.include_volumes" type="checkbox" class="accent-indigo-500" />
            Тома стеков со всех узлов
          </label>
          <label class="flex items-center gap-2 text-sm cursor-pointer">
            <input v-model="form.enabled" type="checkbox" class="accent-indigo-500" />
            Включено
          </label>
        </div>

        <p v-if="formError" class="text-xs" style="color: #f87171">{{ formError }}</p>
      </div>

      <template #footer>
        <BaseButton @click="formOpen = false">Отмена</BaseButton>
        <BaseButton variant="primary" :loading="saving" @click="save">Сохранить</BaseButton>
      </template>
    </BaseModal>

    <!-- Лог прогона -->
    <BaseModal v-model="logOpen" :title="logTitle" width="52rem">
      <LogViewer :lines="logLines" height="26rem" :live="!logDone" @clear="logLines = []" />
      <p v-if="!logDone" class="text-xs text-dim mt-2">Операция идёт — окно можно закрыть, она не прервётся.</p>
      <template #footer>
        <BaseButton @click="logOpen = false">Закрыть</BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
