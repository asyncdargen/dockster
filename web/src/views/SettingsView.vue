<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  Copy,
  KeyRound,
  Moon,
  Plus,
  Save,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Sun,
  Trash2,
} from 'lucide-vue-next'
import PageHeader from '@/components/ui/PageHeader.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import TabsNav from '@/components/ui/TabsNav.vue'
import { api, errorMessage } from '@/api'
import type { ApiToken, Registry, SSHPubKey } from '@/api/types'
import { useSystemStore } from '@/stores/system'
import { useThemeStore } from '@/stores/theme'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'
import { formatBytes, formatDate, formatRelative } from '@/utils/format'

const system = useSystemStore()
const theme = useThemeStore()
const toasts = useToastStore()
const confirm = useConfirmStore()

const loading = ref(true)
const saving = ref(false)

/** Настроек накопилось на девять карточек — держим их разложенными по разделам. */
const SECTIONS = [
  { key: 'general', label: 'Общие', icon: SlidersHorizontal },
  { key: 'access', label: 'Доступ', icon: ShieldCheck },
  { key: 'infra', label: 'Инфраструктура', icon: KeyRound },
  { key: 'system', label: 'Система', icon: Server },
]
const tab = ref('general')

// Общие настройки
const sharedNetwork = ref('')
const autoUpdateCron = ref('')
const logTail = ref(200)

// Доступ к панели
const listen = ref('')
const panelHostname = ref('')
const panelTarget = ref('')
const nodeImage = ref('')
const agentPort = ref(8081)

// Реестры образов
const registries = ref<Registry[]>([])
const registriesLoading = ref(true)
const regOpen = ref(false)
const regName = ref('')
const regUrl = ref('')
const regUser = ref('')
const regPassword = ref('')
const regSaving = ref(false)
const regError = ref('')
const relogin = ref(false)

// Публичные ключи SSH: их Dockster раскладывает по машинам управляемых узлов
const sshKeys = ref<SSHPubKey[]>([])
const sshKeysLoading = ref(true)
const keyOpen = ref(false)
const keyName = ref('')
const keyBody = ref('')
const keySaving = ref(false)
const keyError = ref('')

// Смена пароля
const oldPassword = ref('')
const newPassword = ref('')
const repeatPassword = ref('')
const passwordError = ref('')
const changing = ref(false)

// API-токены
const tokens = ref<ApiToken[]>([])
const tokensLoading = ref(true)
const tokenModal = ref(false)
const tokenName = ref('')
const tokenScope = ref<'read' | 'write'>('read')
const tokenDays = ref(0)
const tokenError = ref('')
const creatingToken = ref(false)
const removingToken = ref(0)

// Показывается один раз сразу после создания
const freshToken = ref('')
const freshModal = ref(false)

const info = computed(() => system.info)

/** Команда подключения MCP: в карточке — с плейсхолдером, сразу после создания — с реальным токеном. */
function mcpCommand(token?: string): string {
  return `claude mcp add --transport http dockster ${window.location.origin}/mcp --header "Authorization: Bearer ${token || '<токен>'}"`
}

function scopeLabel(scopes: string[] | null | undefined): string {
  return (scopes ?? []).includes('write') ? 'чтение и запись' : 'чтение'
}

async function loadTokens(): Promise<void> {
  try {
    tokens.value = (await api.tokens.list()) ?? []
  } catch (e) {
    toasts.error('Не удалось загрузить токены', errorMessage(e))
  } finally {
    tokensLoading.value = false
  }
}

function openTokenModal(): void {
  tokenName.value = ''
  tokenScope.value = 'read'
  tokenDays.value = 0
  tokenError.value = ''
  tokenModal.value = true
}

async function createToken(): Promise<void> {
  const n = tokenName.value.trim()
  if (!n) {
    tokenError.value = 'Укажите название токена'
    return
  }
  creatingToken.value = true
  tokenError.value = ''
  try {
    const res = await api.tokens.create({
      name: n,
      scopes: tokenScope.value === 'write' ? ['read', 'write'] : ['read'],
      expires_days: Number(tokenDays.value) || 0,
    })
    tokenModal.value = false
    freshToken.value = res.token
    freshModal.value = true
    await loadTokens()
  } catch (e) {
    tokenError.value = errorMessage(e)
  } finally {
    creatingToken.value = false
  }
}

async function removeToken(t: ApiToken): Promise<void> {
  const res = await confirm.ask({
    title: 'Удалить токен?',
    text: `Токен «${t.name}» перестанет работать сразу. Все интеграции, которые им пользуются, потеряют доступ.`,
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!res.ok) return
  removingToken.value = t.id
  try {
    await api.tokens.remove(t.id)
    toasts.success('Токен удалён', t.name)
    await loadTokens()
  } catch (e) {
    toasts.error('Не удалось удалить токен', errorMessage(e))
  } finally {
    removingToken.value = 0
  }
}

// Закрыли окно — значение из памяти убираем, показать повторно всё равно нельзя
watch(freshModal, (open) => {
  if (!open) freshToken.value = ''
})

async function copy(text: string, what = 'Скопировано'): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    toasts.success(what)
  } catch {
    toasts.error('Не удалось скопировать')
  }
}

async function loadAll(): Promise<void> {
  void loadTokens()
  void loadRegistries()
  void loadSshKeys()
  try {
    const [s] = await Promise.all([system.fetchSettings(), system.fetchInfo()])
    sharedNetwork.value = s.shared_network ?? ''
    autoUpdateCron.value = s.auto_update_cron ?? ''
    logTail.value = s.log_tail || 200
    listen.value = s.listen ?? ''
    panelHostname.value = s.panel_hostname ?? ''
    panelTarget.value = s.panel_target ?? ''
    nodeImage.value = s.node_image ?? ''
    agentPort.value = s.agent_port || 8081
  } catch (e) {
    toasts.error('Не удалось загрузить настройки', errorMessage(e))
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  saving.value = true
  try {
    await system.saveSettings({
      shared_network: sharedNetwork.value.trim(),
      auto_update_cron: autoUpdateCron.value.trim(),
      log_tail: Number(logTail.value) || 200,
      listen: listen.value.trim(),
      panel_hostname: panelHostname.value.trim(),
      panel_target: panelTarget.value.trim(),
      node_image: nodeImage.value.trim(),
      agent_port: Number(agentPort.value) || 8081,
    })
    toasts.success('Настройки сохранены')
  } catch (e) {
    toasts.error('Не удалось сохранить настройки', errorMessage(e))
  } finally {
    saving.value = false
  }
}

// --- реестры образов ---

async function loadRegistries(): Promise<void> {
  try {
    registries.value = await api.registries.list()
  } catch (e) {
    toasts.error('Не удалось загрузить реестры', errorMessage(e))
  } finally {
    registriesLoading.value = false
  }
}

function openRegistry(): void {
  regName.value = ''
  regUrl.value = ''
  regUser.value = ''
  regPassword.value = ''
  regError.value = ''
  regOpen.value = true
}

async function saveRegistry(): Promise<void> {
  if (!regUrl.value.trim()) {
    regError.value = 'Укажите адрес реестра'
    return
  }
  regSaving.value = true
  regError.value = ''
  try {
    await api.registries.create({
      name: regName.value.trim() || regUrl.value.trim(),
      url: regUrl.value.trim(),
      username: regUser.value.trim(),
      password: regPassword.value,
    })
    regOpen.value = false
    toasts.success('Реестр добавлен')
    await loadRegistries()
  } catch (e) {
    regError.value = errorMessage(e)
  } finally {
    regSaving.value = false
  }
}

async function removeRegistry(r: Registry): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить реестр ${r.name}?`,
    text: 'Образы, уже скачанные из него, останутся. Новые pull перестанут авторизовываться.',
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!res.ok) return
  try {
    await api.registries.remove(r.id)
    await loadRegistries()
  } catch (e) {
    toasts.error('Не удалось удалить реестр', errorMessage(e))
  }
}

/** Повторный docker login на всех узлах — нужен после пересоздания контейнеров. */
async function reloginRegistries(): Promise<void> {
  relogin.value = true
  try {
    registries.value = await api.registries.login()
    const bad = registries.value.filter((r) => !r.logged_in)
    if (bad.length) toasts.error('Не во все реестры удалось войти', bad.map((r) => r.name).join(', '))
    else toasts.success('Авторизация обновлена')
  } catch (e) {
    toasts.error('Не удалось выполнить вход', errorMessage(e))
  } finally {
    relogin.value = false
  }
}

// --- публичные ключи SSH ---

async function loadSshKeys(): Promise<void> {
  try {
    sshKeys.value = (await api.sshKeys.list()) ?? []
  } catch (e) {
    toasts.error('Не удалось загрузить ключи SSH', errorMessage(e))
  } finally {
    sshKeysLoading.value = false
  }
}

function openKey(): void {
  keyName.value = ''
  keyBody.value = ''
  keyError.value = ''
  keyOpen.value = true
}

async function saveKey(): Promise<void> {
  if (!keyBody.value.trim()) {
    keyError.value = 'Вставьте публичный ключ'
    return
  }
  keySaving.value = true
  keyError.value = ''
  try {
    await api.sshKeys.create({ name: keyName.value.trim(), key: keyBody.value.trim() })
    keyOpen.value = false
    toasts.success('Ключ добавлен', 'Узлы с управляемым доступом обновятся в фоне')
    await loadSshKeys()
  } catch (e) {
    keyError.value = errorMessage(e)
  } finally {
    keySaving.value = false
  }
}

async function removeKey(k: SSHPubKey): Promise<void> {
  const res = await confirm.ask({
    title: `Удалить ключ ${k.name}?`,
    text: 'Ключ уберут с машин всех узлов, которыми Dockster управляет по SSH. Если это ваш единственный ключ, доступ к серверам останется только у самого Dockster.',
    confirmLabel: 'Удалить',
    danger: true,
  })
  if (!res.ok) return
  try {
    await api.sshKeys.remove(k.id)
    await loadSshKeys()
  } catch (e) {
    toasts.error('Не удалось удалить ключ', errorMessage(e))
  }
}

async function changePassword(): Promise<void> {
  passwordError.value = ''
  if (!oldPassword.value) {
    passwordError.value = 'Введите текущий пароль'
    return
  }
  if (newPassword.value.length < 6) {
    passwordError.value = 'Новый пароль должен быть не короче 6 символов'
    return
  }
  if (newPassword.value !== repeatPassword.value) {
    passwordError.value = 'Пароли не совпадают'
    return
  }
  changing.value = true
  try {
    await api.auth.changePassword(oldPassword.value, newPassword.value)
    toasts.success('Пароль изменён')
    oldPassword.value = ''
    newPassword.value = ''
    repeatPassword.value = ''
  } catch (e) {
    passwordError.value = errorMessage(e)
  } finally {
    changing.value = false
  }
}

onMounted(loadAll)
</script>

<template>
  <div>
    <PageHeader title="Настройки" subtitle="Параметры Dockster, доступ и информация о хосте" />

    <LoadingBlock v-if="loading" />

    <div v-else class="grid grid-cols-1 lg:grid-cols-[13rem_1fr] gap-4 items-start">
      <!-- Разделы: раньше всё висело одной простынёй, и найти нужное было негде -->
      <nav class="card p-2 hidden lg:block lg:sticky lg:top-4 space-y-1">
        <button
          v-for="s in SECTIONS"
          :key="s.key"
          type="button"
          class="w-full flex items-center gap-2 px-2.5 py-2 rounded-lg text-sm text-left transition-colors"
          :style="
            tab === s.key
              ? { backgroundColor: 'var(--c-accent-soft)', color: 'var(--c-accent)' }
              : {}
          "
          @click="tab = s.key"
        >
          <component :is="s.icon" class="w-4 h-4 shrink-0" />
          {{ s.label }}
        </button>
      </nav>

      <div class="lg:hidden">
        <TabsNav v-model="tab" :tabs="SECTIONS.map((s) => ({ key: s.key, label: s.label }))" />
      </div>

      <div class="min-w-0">
        <section v-show="tab === 'general'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
          <BaseCard title="Общие" subtitle="Поведение Dockster по умолчанию">
            <div class="space-y-4">
              <div>
                <label class="label">Общая docker-сеть</label>
                <input v-model="sharedNetwork" class="field font-mono" placeholder="dockster_shared" />
                <p class="text-[11px] text-faint mt-1">
                  К этой сети подключаются сервисы всех стеков — через неё они видят друг друга по имени,
                  и через неё же cloudflared достаёт контейнеры. Оставьте поле пустым, чтобы отключить
                  общую сеть: тогда стеки будут связаны только сетями своих пространств.
                </p>
              </div>

              <div>
                <label class="label">Cron авто-обновления</label>
                <input v-model="autoUpdateCron" class="field font-mono" placeholder="0 4 * * *" />
                <p class="text-[11px] text-faint mt-1">
                  Формат <code class="font-mono">мин час день месяц день_недели</code>, например
                  <code class="font-mono">0 4 * * *</code> — каждый день в 4:00. Пусто — авто-обновление
                  выключено.
                </p>
              </div>

              <div>
                <label class="label">Строк логов по умолчанию</label>
                <input v-model.number="logTail" type="number" min="10" max="10000" class="field font-mono" />
                <p class="text-[11px] text-faint mt-1">Сколько последних строк подтягивать при открытии логов.</p>
              </div>

              <div class="flex justify-end">
                <BaseButton size="sm" variant="primary" :loading="saving" @click="save">
                  <Save class="w-4 h-4" />
                  Сохранить
                </BaseButton>
              </div>
            </div>
          </BaseCard>

          <BaseCard title="Оформление" subtitle="Тема интерфейса">
            <div class="flex items-center justify-between gap-3">
              <div class="flex items-center gap-2 text-sm">
                <component :is="theme.theme === 'dark' ? Moon : Sun" class="w-4 h-4 text-dim" />
                {{ theme.theme === 'dark' ? 'Тёмная тема' : 'Светлая тема' }}
              </div>
              <BaseButton size="sm" @click="theme.toggle()">
                <component :is="theme.theme === 'dark' ? Sun : Moon" class="w-4 h-4" />
                {{ theme.theme === 'dark' ? 'Включить светлую' : 'Включить тёмную' }}
              </BaseButton>
            </div>
          </BaseCard>
        </section>

        <section v-show="tab === 'access'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
          <BaseCard title="Доступ к панели" subtitle="Где панель слушает и как публикуется">
            <div class="space-y-4">
              <div>
                <label class="label">Адрес прослушивания</label>
                <input v-model="listen" class="field font-mono" placeholder=":8080" />
                <p class="text-[11px] text-faint mt-1">
                  <code class="font-mono">:8080</code> — доступна на всех интерфейсах,
                  <code class="font-mono">127.0.0.1:8080</code> — только с самой машины. Применится
                  после перезапуска Dockster. Пусто — значение из
                  <code class="font-mono">DOCKSTER_LISTEN</code>.
                </p>
                <p class="text-[11px] text-faint mt-1">
                  Если Dockster запущен в docker, поменяйте заодно
                  <code class="font-mono">DOCKSTER_LISTEN</code> и публикацию порта в его compose —
                  иначе healthcheck контейнера будет смотреть на старый порт.
                </p>
                <p
                  v-if="listen.trim() && !listen.trim().startsWith('127.0.0.1')"
                  class="text-[11px] mt-1"
                  style="color: #f59e0b"
                >
                  Панель будет видна на всех интерфейсах машины. Если она уже опубликована через
                  cloudflared, безопаснее указать 127.0.0.1.
                </p>
              </div>

              <div>
                <label class="label">Домен панели (cloudflared)</label>
                <input
                  v-model="panelHostname"
                  class="field font-mono"
                  placeholder="dockster.example.com"
                />
                <p class="text-[11px] text-faint mt-1">
                  Панель попадёт в ingress туннеля, и порт наружу выставлять не нужно. cloudflared
                  ходит к ней по внутренней сети docker. Не забудьте применить конфигурацию на вкладке
                  Cloudflare.
                </p>
              </div>

              <div>
                <label class="label">Адрес панели для туннеля</label>
                <input v-model="panelTarget" class="field font-mono" placeholder="определяется сам" />
                <p class="text-[11px] text-faint mt-1">
                  Обычно не нужен: Dockster находит свой контейнер сам. Заполните, если он запущен не в
                  docker — например <code class="font-mono">http://172.17.0.1:8080</code>.
                </p>
              </div>

              <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label class="label">Образ для новых узлов</label>
                  <input
                    v-model="nodeImage"
                    class="field font-mono"
                    placeholder="ghcr.io/asyncdargen/dockster:latest"
                  />
                  <p class="text-[11px] text-faint mt-1">
                    подставляется в скрипт установки узла и в установку по SSH
                  </p>
                </div>
                <div>
                  <label class="label">Порт агента</label>
                  <input v-model.number="agentPort" type="number" min="1" max="65535" class="field font-mono" />
                  <p class="text-[11px] text-faint mt-1">
                    какой порт агент занимает на новой машине
                  </p>
                </div>
              </div>

              <div class="flex justify-end">
                <BaseButton size="sm" variant="primary" :loading="saving" @click="save">
                  <Save class="w-4 h-4" />
                  Сохранить
                </BaseButton>
              </div>
            </div>
          </BaseCard>

          <BaseCard title="Смена пароля" subtitle="Учётная запись администратора">
            <div class="space-y-4">
              <div>
                <label class="label">Текущий пароль</label>
                <input v-model="oldPassword" type="password" class="field" autocomplete="current-password" />
              </div>
              <div>
                <label class="label">Новый пароль</label>
                <input v-model="newPassword" type="password" class="field" autocomplete="new-password" />
                <p class="text-[11px] text-faint mt-1">Минимум 6 символов.</p>
              </div>
              <div>
                <label class="label">Повторите новый пароль</label>
                <input v-model="repeatPassword" type="password" class="field" autocomplete="new-password" />
              </div>

              <p v-if="passwordError" class="text-xs" style="color: #f87171">{{ passwordError }}</p>

              <div class="flex justify-end">
                <BaseButton size="sm" variant="primary" :loading="changing" @click="changePassword">
                  <KeyRound class="w-4 h-4" />
                  Сменить пароль
                </BaseButton>
              </div>
            </div>
          </BaseCard>

          <BaseCard
            title="API-токены"
            subtitle="Доступ к Dockster для скриптов и MCP"
            :padded="false"
          >
            <template #actions>
              <BaseButton size="sm" variant="primary" @click="openTokenModal">
                <Plus class="w-4 h-4" />
                Создать токен
              </BaseButton>
            </template>

            <LoadingBlock v-if="tokensLoading" />

            <EmptyState
              v-else-if="!tokens.length"
              title="Токенов нет"
              text="Токен нужен, чтобы ходить в API снаружи или подключить Dockster к Claude по MCP."
              :icon="KeyRound"
            >
              <BaseButton size="sm" variant="primary" @click="openTokenModal">
                <Plus class="w-4 h-4" />
                Создать токен
              </BaseButton>
            </EmptyState>

            <div v-else class="overflow-x-auto">
              <table class="w-full text-sm">
                <thead>
                  <tr class="text-left text-xs text-dim border-b" style="border-color: var(--c-border)">
                    <th class="font-medium px-4 py-2">Название</th>
                    <th class="font-medium px-3 py-2">Префикс</th>
                    <th class="font-medium px-3 py-2">Права</th>
                    <th class="font-medium px-3 py-2">Создан</th>
                    <th class="font-medium px-3 py-2">Использовался</th>
                    <th class="font-medium px-3 py-2">Срок</th>
                    <th class="px-3 py-2"></th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="t in tokens"
                    :key="t.id"
                    class="border-b last:border-0"
                    style="border-color: var(--c-border)"
                  >
                    <td class="px-4 py-2 font-medium">{{ t.name }}</td>
                    <td class="px-3 py-2 font-mono text-xs text-dim">{{ t.prefix }}…</td>
                    <td class="px-3 py-2 text-xs text-dim">{{ scopeLabel(t.scopes) }}</td>
                    <td class="px-3 py-2 text-xs text-dim whitespace-nowrap">
                      {{ formatDate(t.created_at) }}
                    </td>
                    <td class="px-3 py-2 text-xs text-dim whitespace-nowrap">
                      {{ t.last_used_at ? formatRelative(t.last_used_at) : 'ни разу' }}
                    </td>
                    <td class="px-3 py-2 text-xs text-dim whitespace-nowrap">
                      {{ t.expires_at ? formatDate(t.expires_at) : 'бессрочно' }}
                    </td>
                    <td class="px-3 py-2">
                      <div class="flex justify-end">
                        <BaseButton
                          size="xs"
                          variant="danger"
                          :loading="removingToken === t.id"
                          title="Удалить токен"
                          @click="removeToken(t)"
                        >
                          <Trash2 class="w-3.5 h-3.5" />
                        </BaseButton>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div class="p-4 border-t" style="border-color: var(--c-border)">
              <p class="label">Подключение к Claude</p>
              <div class="relative">
                <pre
                  class="font-mono text-xs whitespace-pre-wrap break-all rounded-lg p-3 pr-24"
                  style="background-color: #0a0c10; color: #cdd3de"
                  >{{ mcpCommand() }}</pre
                >
                <div class="absolute top-2 right-2">
                  <BaseButton size="xs" @click="copy(mcpCommand(), 'Команда скопирована')">
                    <Copy class="w-3.5 h-3.5" />
                    Скопировать
                  </BaseButton>
                </div>
              </div>
              <p class="text-[11px] text-faint mt-2">
                Для MCP нужен токен с правом записи — иначе Claude сможет только смотреть, но не
                управлять стеками.
              </p>
            </div>
          </BaseCard>
        </section>

        <section v-show="tab === 'infra'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
          <BaseCard title="Реестры образов" subtitle="Приватные registry, куда логинятся узлы">
            <template #actions>
              <div class="flex items-center gap-2">
                <BaseButton
                  v-if="registries.length"
                  size="sm"
                  :loading="relogin"
                  @click="reloginRegistries"
                >
                  Войти заново
                </BaseButton>
                <BaseButton size="sm" variant="primary" @click="openRegistry">
                  <Plus class="w-3.5 h-3.5" />
                  Добавить
                </BaseButton>
              </div>
            </template>

            <LoadingBlock v-if="registriesLoading" />
            <div v-else-if="registries.length" class="space-y-2">
              <div
                v-for="r in registries"
                :key="r.id"
                class="rounded-lg p-3 flex items-start justify-between gap-3"
                style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
              >
                <div class="min-w-0">
                  <p class="text-sm font-medium truncate">{{ r.name }}</p>
                  <p class="font-mono text-[11px] text-faint truncate">
                    {{ r.url }}<span v-if="r.username"> · {{ r.username }}</span>
                  </p>
                  <p v-if="r.last_error" class="text-[11px] mt-1" style="color: #f87171">
                    {{ r.last_error }}
                  </p>
                </div>
                <div class="flex items-center gap-2 shrink-0">
                  <span
                    class="px-1.5 py-0.5 rounded-md text-[11px]"
                    :style="
                      r.logged_in
                        ? { backgroundColor: 'rgba(16,185,129,0.15)', color: '#10b981' }
                        : { backgroundColor: 'rgba(248,113,113,0.15)', color: '#f87171' }
                    "
                  >
                    {{ r.logged_in ? 'вход выполнен' : 'нет входа' }}
                  </span>
                  <button
                    type="button"
                    class="p-1.5 rounded-md hover:opacity-70"
                    style="color: #ef4444"
                    title="Удалить"
                    @click="removeRegistry(r)"
                  >
                    <Trash2 class="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
              <p class="text-[11px] text-faint">
                Авторизация хранится в конфиге docker на узле и восстанавливается при старте Dockster.
              </p>
            </div>
            <EmptyState
              v-else
              title="Реестров нет"
              text="Добавьте приватный registry, чтобы стеки могли тянуть образы из него."
              :icon="Server"
            />
          </BaseCard>

          <BaseCard title="Ключи SSH" subtitle="Кого пускать на машины узлов">
            <template #actions>
              <BaseButton size="sm" variant="primary" @click="openKey">
                <Plus class="w-3.5 h-3.5" />
                Добавить
              </BaseButton>
            </template>

            <LoadingBlock v-if="sshKeysLoading" />
            <div v-else-if="sshKeys.length" class="space-y-2">
              <div
                v-for="k in sshKeys"
                :key="k.id"
                class="rounded-lg p-3 flex items-start justify-between gap-3"
                style="background-color: var(--c-surface-2, rgba(127, 127, 127, 0.06))"
              >
                <div class="min-w-0">
                  <p class="text-sm font-medium truncate">{{ k.name }}</p>
                  <p class="font-mono text-[11px] text-faint truncate" :title="k.key">
                    {{ k.fingerprint || k.key }}
                  </p>
                  <p class="text-[11px] text-faint mt-0.5">добавлен {{ formatDate(k.created_at) }}</p>
                </div>
                <button
                  type="button"
                  class="p-1.5 rounded-md hover:opacity-70 shrink-0"
                  style="color: #ef4444"
                  title="Удалить"
                  @click="removeKey(k)"
                >
                  <Trash2 class="w-3.5 h-3.5" />
                </button>
              </div>
              <p class="text-[11px] text-faint">
                Ключи раскладываются по узлам, у которых включено «Управлять SSH-доступом»: список
                применяется целиком, а чужие строки в authorized_keys остаются нетронутыми.
              </p>
            </div>
            <EmptyState
              v-else
              title="Ключей нет"
              text="Добавьте свой публичный ключ, чтобы Dockster разложил его по машинам узлов и выключил на них вход по паролю."
              :icon="KeyRound"
            >
              <BaseButton size="sm" variant="primary" @click="openKey">
                <Plus class="w-3.5 h-3.5" />
                Добавить ключ
              </BaseButton>
            </EmptyState>
          </BaseCard>
        </section>

        <section v-show="tab === 'system'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
          <BaseCard title="Система" subtitle="Версии и ресурсы хоста">
            <dl v-if="info" class="grid grid-cols-2 gap-x-4 gap-y-3 text-sm">
              <div>
                <dt class="label">Dockster</dt>
                <dd class="font-mono text-xs">{{ info.dockster_version || '—' }}</dd>
              </div>
              <div>
                <dt class="label">Docker</dt>
                <dd class="font-mono text-xs">{{ info.docker_version || '—' }}</dd>
              </div>
              <div>
                <dt class="label">Compose</dt>
                <dd class="font-mono text-xs">{{ info.compose_version || '—' }}</dd>
              </div>
              <div>
                <dt class="label">ОС</dt>
                <dd class="text-xs text-dim">{{ info.os || '—' }}</dd>
              </div>
              <div>
                <dt class="label">CPU</dt>
                <dd class="font-mono text-xs">{{ info.cpu }} ядер</dd>
              </div>
              <div>
                <dt class="label">Память</dt>
                <dd class="font-mono text-xs">{{ formatBytes(info.mem_total) }}</dd>
              </div>
              <div>
                <dt class="label">Контейнеры</dt>
                <dd class="font-mono text-xs">
                  {{ info.containers.running }}/{{ info.containers.total }} запущено
                </dd>
              </div>
              <div>
                <dt class="label">Образов</dt>
                <dd class="font-mono text-xs">{{ info.images }}</dd>
              </div>
              <div class="col-span-2">
                <dt class="label">Каталог данных</dt>
                <dd class="font-mono text-xs break-all">{{ info.data_dir || '—' }}</dd>
              </div>
            </dl>
            <div v-else class="flex items-center gap-2 text-sm text-dim">
              <Server class="w-4 h-4" />
              Нет данных о системе
            </div>
          </BaseCard>
        </section>
      </div>
    </div>

    <BaseModal v-model="tokenModal" title="Новый токен" width="30rem">
      <div class="space-y-4">
        <div>
          <label class="label">Название</label>
          <input v-model="tokenName" class="field" placeholder="Claude MCP" />
        </div>

        <div>
          <label class="label">Права</label>
          <select v-model="tokenScope" class="field">
            <option value="read">Только чтение</option>
            <option value="write">Чтение и запись</option>
          </select>
        </div>

        <div>
          <label class="label">Срок действия, дней</label>
          <input v-model.number="tokenDays" type="number" min="0" class="field font-mono" />
          <p class="text-[11px] text-faint mt-1">0 — бессрочно.</p>
        </div>

        <p v-if="tokenError" class="text-xs" style="color: #f87171">{{ tokenError }}</p>
      </div>

      <template #footer>
        <BaseButton size="sm" @click="tokenModal = false">Отмена</BaseButton>
        <BaseButton size="sm" variant="primary" :loading="creatingToken" @click="createToken">
          Создать
        </BaseButton>
      </template>
    </BaseModal>

    <BaseModal v-model="freshModal" title="Токен создан" width="34rem">
      <div class="space-y-3">
        <p class="text-sm">
          Скопируйте значение прямо сейчас — повторно оно не отобразится. Если потеряете, придётся
          создавать новый токен.
        </p>

        <div
          class="font-mono text-base break-all rounded-lg p-3"
          style="background-color: #0a0c10; color: #cdd3de"
        >
          {{ freshToken }}
        </div>

        <div class="flex justify-end">
          <BaseButton size="sm" variant="primary" @click="copy(freshToken, 'Токен скопирован')">
            <Copy class="w-4 h-4" />
            Скопировать
          </BaseButton>
        </div>

        <div>
          <p class="label">Подключение к Claude</p>
          <div class="relative">
            <pre
              class="font-mono text-xs whitespace-pre-wrap break-all rounded-lg p-3 pr-24"
              style="background-color: #0a0c10; color: #cdd3de"
              >{{ mcpCommand(freshToken) }}</pre
            >
            <div class="absolute top-2 right-2">
              <BaseButton size="xs" @click="copy(mcpCommand(freshToken), 'Команда скопирована')">
                <Copy class="w-3.5 h-3.5" />
                Скопировать
              </BaseButton>
            </div>
          </div>
          <p class="text-[11px] text-faint mt-2">
            Для MCP нужен токен с правом записи — иначе Claude сможет только смотреть, но не
            управлять стеками.
          </p>
        </div>
      </div>

      <template #footer>
        <BaseButton size="sm" variant="primary" @click="freshModal = false">Готово</BaseButton>
      </template>
    </BaseModal>

    <BaseModal v-model="regOpen" title="Новый реестр">
      <div class="space-y-3">
        <div>
          <label class="label">Адрес</label>
          <input v-model="regUrl" class="field font-mono text-xs" placeholder="docker.example.com" />
          <p class="text-[11px] text-faint mt-1">
            Хост реестра без схемы. Для Docker Hub оставьте
            <code class="font-mono">docker.io</code>.
          </p>
        </div>
        <div>
          <label class="label">Название</label>
          <input v-model="regName" class="field text-xs" placeholder="совпадает с адресом" />
        </div>
        <div>
          <label class="label">Пользователь</label>
          <input v-model="regUser" class="field font-mono text-xs" autocomplete="off" />
        </div>
        <div>
          <label class="label">Пароль или токен</label>
          <input
            v-model="regPassword"
            type="password"
            class="field font-mono text-xs"
            autocomplete="new-password"
          />
        </div>
        <p v-if="regError" class="text-xs" style="color: #f87171">{{ regError }}</p>
      </div>
      <template #footer>
        <BaseButton size="sm" @click="regOpen = false">Отмена</BaseButton>
        <BaseButton size="sm" variant="primary" :loading="regSaving" @click="saveRegistry">
          Добавить
        </BaseButton>
      </template>
    </BaseModal>

    <BaseModal v-model="keyOpen" title="Новый ключ SSH" width="34rem">
      <div class="space-y-3">
        <div>
          <label class="label">Публичный ключ</label>
          <textarea
            v-model="keyBody"
            class="field font-mono text-xs"
            rows="4"
            spellcheck="false"
            placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5... user@laptop"
          ></textarea>
          <p class="text-[11px] text-faint mt-1">
            Содержимое <code class="font-mono">~/.ssh/id_ed25519.pub</code> с вашей машины.
            Приватный ключ вставлять не нужно и не следует.
          </p>
        </div>
        <div>
          <label class="label">Название</label>
          <input v-model="keyName" class="field" placeholder="берётся из комментария ключа" />
        </div>
        <p v-if="keyError" class="text-xs" style="color: #f87171">{{ keyError }}</p>
      </div>
      <template #footer>
        <BaseButton size="sm" @click="keyOpen = false">Отмена</BaseButton>
        <BaseButton size="sm" variant="primary" :loading="keySaving" @click="saveKey">
          Добавить
        </BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
