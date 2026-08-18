<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { CheckCircle2, Loader2, Terminal } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import LogViewer from '@/components/ui/LogViewer.vue'
import TabsNav from '@/components/ui/TabsNav.vue'
import BootstrapScript from './BootstrapScript.vue'
import SshKeyBlock from './SshKeyBlock.vue'
import { api, errorMessage } from '@/api'
import type {
  BootstrapInfo,
  ClusterNode,
  NodePayload,
  ProvisionPayload,
  SSHKeyInfo,
} from '@/api/types'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{ modelValue: boolean; editing: ClusterNode | null }>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; saved: [ClusterNode] }>()

const toasts = useToastStore()

const tab = ref<'manual' | 'ssh'>('manual')
const tabs = [
  { key: 'manual', label: 'Вручную' },
  { key: 'ssh', label: 'По SSH' },
]

// --- Общая форма (вкладка «Вручную» и редактирование) ---
const name = ref('')
const endpoint = ref('')
const token = ref('')
const description = ref('')
const wgEnabled = ref(false)
const wgEndpoint = ref('')
const wgPort = ref(51820)
const wgAddress = ref('')
const dockerSubnet = ref('')
const manageSsh = ref(false)

const saving = ref(false)
const formError = ref('')

// --- Вкладка «По SSH» ---
const sshHost = ref('')
const sshPort = ref(22)
const sshUser = ref('root')
const sshAuth = ref<'password' | 'key' | 'managed'>('managed')
const sshPassword = ref('')
const sshKeyText = ref('')
const sshPassphrase = ref('')
const saveCredentials = ref(false)
const agentPort = ref<number | null>(null)
const endpointOverride = ref('')

const provisioning = ref(false)
const provisionLog = ref<string[]>([])
const provisionDone = ref(false)
const provisionedNode = ref<ClusterNode | null>(null)

const managedKey = ref<SSHKeyInfo | null>(null)
const bootstrapPort = ref(0)

const isEdit = computed(() => props.editing !== null)
// Управлять доступом можно только там, где есть чем зайти на машину.
const hasSsh = computed(() => props.editing?.has_ssh ?? false)
const title = computed(() => (isEdit.value ? 'Редактирование узла' : 'Новый узел'))

// Пока идёт установка, закрывать модалку нельзя: поток лога потеряется
const closable = computed(() => !provisioning.value)

const authOptions = [
  { key: 'password', label: 'Пароль' },
  { key: 'key', label: 'Свой приватный ключ' },
  { key: 'managed', label: 'Ключ Dockster' },
] as const

function reset(): void {
  const n = props.editing
  tab.value = 'manual'
  name.value = n?.name ?? ''
  endpoint.value = n?.endpoint ?? ''
  token.value = ''
  description.value = n?.description ?? ''
  wgEnabled.value = n?.wg_enabled ?? false
  wgEndpoint.value = n?.wg_endpoint ?? ''
  wgPort.value = n?.wg_port || 51820
  wgAddress.value = n?.wg_address ?? ''
  dockerSubnet.value = n?.docker_subnet ?? ''
  manageSsh.value = n?.manage_ssh ?? false
  formError.value = ''

  sshHost.value = ''
  sshPort.value = 22
  sshUser.value = 'root'
  sshAuth.value = 'managed'
  sshPassword.value = ''
  sshKeyText.value = ''
  sshPassphrase.value = ''
  saveCredentials.value = false
  agentPort.value = null
  endpointOverride.value = ''
  provisionLog.value = []
  provisionDone.value = false
  provisionedNode.value = null
  provisioning.value = false
  bootstrapPort.value = 0
}

watch(
  () => props.modelValue,
  (v) => {
    if (v) reset()
  },
  { immediate: true },
)

function onBootstrap(info: BootstrapInfo): void {
  bootstrapPort.value = info.port
  // Токен подставляем сразу: после скрипта останется вписать только адрес
  if (!token.value) token.value = info.token
}

function close(): void {
  emit('update:modelValue', false)
}

async function submitManual(): Promise<void> {
  const n = name.value.trim()
  if (!n) {
    formError.value = 'Укажите название узла'
    return
  }
  const ep = endpoint.value.trim()
  if (!ep && !props.editing?.local) {
    formError.value = 'Укажите адрес узла'
    return
  }
  if (!props.editing && !token.value.trim()) {
    formError.value = 'Укажите токен агента'
    return
  }

  const payload: NodePayload = {
    name: n,
    endpoint: ep,
    // при редактировании пустой токен означает «не менять»
    token: token.value.trim(),
    description: description.value.trim(),
    wg_enabled: wgEnabled.value,
    wg_endpoint: wgEnabled.value ? wgEndpoint.value.trim() : '',
    wg_port: wgEnabled.value ? Number(wgPort.value) || 51820 : 0,
    wg_address: wgEnabled.value ? wgAddress.value.trim() : '',
    docker_subnet: wgEnabled.value ? dockerSubnet.value.trim() : '',
    manage_ssh: manageSsh.value,
  }

  saving.value = true
  formError.value = ''
  try {
    const saved = props.editing
      ? await api.nodes.update(props.editing.id, payload)
      : await api.nodes.create(payload)
    toasts.success(props.editing ? 'Узел сохранён' : 'Узел добавлен', saved.name)
    emit('saved', saved)
    close()
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}

async function submitSsh(): Promise<void> {
  const n = name.value.trim()
  if (!n) {
    formError.value = 'Укажите название узла'
    return
  }
  const host = sshHost.value.trim()
  if (!host) {
    formError.value = 'Укажите адрес машины'
    return
  }
  if (sshAuth.value === 'password' && !sshPassword.value) {
    formError.value = 'Укажите пароль'
    return
  }
  if (sshAuth.value === 'key' && !sshKeyText.value.trim()) {
    formError.value = 'Вставьте приватный ключ'
    return
  }
  if (sshAuth.value === 'managed' && !managedKey.value?.exists) {
    formError.value = 'Ключ Dockster ещё не создан'
    return
  }

  const payload: ProvisionPayload = {
    name: n,
    description: description.value.trim(),
    host,
    ssh_port: Number(sshPort.value) || 22,
    user: sshUser.value.trim() || 'root',
    auth: sshAuth.value,
    save_credentials: saveCredentials.value,
    wg_enabled: wgEnabled.value,
  }
  if (sshAuth.value === 'password') payload.password = sshPassword.value
  if (sshAuth.value === 'key') {
    payload.private_key = sshKeyText.value
    if (sshPassphrase.value) payload.passphrase = sshPassphrase.value
  }
  if (agentPort.value) payload.agent_port = Number(agentPort.value)
  if (endpointOverride.value.trim()) payload.endpoint = endpointOverride.value.trim()
  if (wgEnabled.value) {
    payload.wg_endpoint = wgEndpoint.value.trim()
    payload.wg_port = Number(wgPort.value) || 51820
  }

  provisioning.value = true
  provisionDone.value = false
  provisionLog.value = []
  formError.value = ''
  try {
    const res = await api.nodes.provision(payload)
    provisionLog.value = res.log ?? []
    provisionedNode.value = res.node
    provisionDone.value = true
    toasts.success('Узел установлен', res.node.name)
    emit('saved', res.node)
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    provisioning.value = false
  }
}

function submit(): void {
  if (isEdit.value || tab.value === 'manual') void submitManual()
  else void submitSsh()
}
</script>

<template>
  <BaseModal
    :model-value="modelValue"
    :title="title"
    width="38rem"
    :closable="closable"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <TabsNav
      v-if="!isEdit && !provisioning && !provisionDone"
      v-model="tab"
      :tabs="tabs"
      class="mb-4"
    />

    <!-- Вкладка «Вручную» и режим редактирования -->
    <div v-show="isEdit || tab === 'manual'" class="space-y-4">
      <div v-if="!isEdit" class="rounded-lg border p-3" style="border-color: var(--c-border)">
        <div class="flex items-center gap-2 mb-2">
          <Terminal class="w-3.5 h-3.5 text-dim" />
          <span class="text-xs font-medium">Быстрая установка</span>
        </div>
        <BootstrapScript @loaded="onBootstrap" />
      </div>

      <div>
        <label class="label">Название</label>
        <input v-model="name" class="field" placeholder="worker-1" />
      </div>

      <div v-if="!editing?.local">
        <label class="label">Адрес</label>
        <input v-model="endpoint" class="field font-mono" placeholder="http://10.0.0.5:8080" />
        <p v-if="!isEdit" class="text-[11px] text-faint mt-1">
          скрипт напечатает его в конце установки
        </p>
      </div>

      <div>
        <label class="label">Токен</label>
        <input
          v-model="token"
          class="field font-mono"
          type="password"
          autocomplete="off"
          :placeholder="isEdit ? '••••••••' : ''"
        />
        <p class="text-[11px] text-faint mt-1">
          значение <code class="font-mono">DOCKSTER_AGENT_TOKEN</code> с той машины<span
            v-if="isEdit"
          >
            — оставьте пустым, чтобы не менять</span
          ><span v-else> — уже подставлен из скрипта выше</span>
        </p>
      </div>

      <div>
        <label class="label">Описание</label>
        <input v-model="description" class="field" placeholder="Сервер в Амстердаме" />
      </div>

      <label class="flex items-center gap-2 text-sm cursor-pointer">
        <input v-model="wgEnabled" type="checkbox" class="accent-indigo-500" />
        Подключить к приватной сети
      </label>

      <template v-if="wgEnabled">
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label class="label">Адрес и порт для других узлов</label>
            <input v-model="wgEndpoint" class="field font-mono" placeholder="1.2.3.4:51820" />
            <p class="text-[11px] text-faint mt-1">
              публичный адрес этой машины, куда подключаются остальные узлы
            </p>
          </div>
          <div>
            <label class="label">Порт WireGuard</label>
            <input
              v-model.number="wgPort"
              type="number"
              min="1"
              max="65535"
              class="field font-mono"
            />
          </div>
        </div>

        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label class="label">Адрес в приватной сети</label>
            <input v-model="wgAddress" class="field font-mono" placeholder="10.77.0.2" />
            <p class="text-[11px] text-faint mt-1">пусто — назначится автоматически</p>
          </div>
          <div>
            <label class="label">Docker-подсеть</label>
            <input v-model="dockerSubnet" class="field font-mono" placeholder="172.29.0.0/16" />
            <p class="text-[11px] text-faint mt-1">
              у каждого узла своя, иначе маршрутизация невозможна
            </p>
          </div>
        </div>
      </template>

      <label class="flex items-center gap-2 text-sm cursor-pointer">
        <input v-model="manageSsh" type="checkbox" class="accent-indigo-500" />
        Управлять SSH-доступом
      </label>
      <p class="text-[11px] text-faint -mt-2">
        Dockster разложит на машину публичные ключи из настроек и
        <b>выключит вход по паролю</b> — останется только вход по ключу. Пароль выключается лишь
        после того, как машина подтвердит, что ключи легли в authorized_keys; чужие ключи не
        трогаются. Выключение флага возвращает вход по паролю.
      </p>
      <p v-if="manageSsh && !hasSsh" class="text-[11px] -mt-2" style="color: #f59e0b">
        У узла не сохранён доступ по SSH — заполните его при установке по SSH или в поле «Сохранить
        доступ у узла», иначе применить политику будет нечем.
      </p>
    </div>

    <!-- Вкладка «По SSH». v-if, а не v-show: ключ Dockster читаем только при заходе сюда -->
    <div v-if="!isEdit && tab === 'ssh'" class="space-y-4">
      <template v-if="!provisioning && !provisionDone">
        <p class="text-xs text-dim">
          Dockster зайдёт на машину, поставит докер и агента, а затем добавит узел в кластер.
          Установка занимает до пятнадцати минут.
        </p>

        <div>
          <label class="label">Название</label>
          <input v-model="name" class="field" placeholder="worker-1" />
        </div>

        <div>
          <label class="label">Описание</label>
          <input v-model="description" class="field" placeholder="Сервер в Амстердаме" />
        </div>

        <div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <div class="sm:col-span-2">
            <label class="label">Адрес машины</label>
            <input v-model="sshHost" class="field font-mono" placeholder="1.2.3.4" />
          </div>
          <div>
            <label class="label">Порт SSH</label>
            <input
              v-model.number="sshPort"
              type="number"
              min="1"
              max="65535"
              class="field font-mono"
            />
          </div>
        </div>

        <div>
          <label class="label">Пользователь</label>
          <input v-model="sshUser" class="field font-mono" placeholder="root" />
        </div>

        <div>
          <label class="label">Способ входа</label>
          <div class="flex flex-wrap gap-3">
            <label
              v-for="o in authOptions"
              :key="o.key"
              class="flex items-center gap-1.5 text-sm cursor-pointer"
            >
              <input
                v-model="sshAuth"
                type="radio"
                :value="o.key"
                class="accent-indigo-500"
              />
              {{ o.label }}
            </label>
          </div>
        </div>

        <div v-if="sshAuth === 'password'">
          <label class="label">Пароль</label>
          <input v-model="sshPassword" class="field font-mono" type="password" autocomplete="off" />
        </div>

        <template v-else-if="sshAuth === 'key'">
          <div>
            <label class="label">Приватный ключ</label>
            <textarea
              v-model="sshKeyText"
              class="field font-mono text-xs"
              rows="6"
              spellcheck="false"
              placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
            ></textarea>
            <p class="text-[11px] text-faint mt-1">
              ключ никуда не уходит дальше этой машины и сохраняется, только если отмечено ниже
            </p>
          </div>
          <div>
            <label class="label">Парольная фраза</label>
            <input
              v-model="sshPassphrase"
              class="field font-mono"
              type="password"
              autocomplete="off"
              placeholder="если ключ без пароля — оставьте пустым"
            />
          </div>
        </template>

        <SshKeyBlock v-else @loaded="managedKey = $event" />

        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label class="label">Порт агента</label>
            <input
              v-model.number="agentPort"
              type="number"
              min="1"
              max="65535"
              class="field font-mono"
              :placeholder="bootstrapPort ? String(bootstrapPort) : 'по умолчанию'"
            />
          </div>
          <div>
            <label class="label">Адрес узла</label>
            <input
              v-model="endpointOverride"
              class="field font-mono"
              placeholder="http://10.77.0.3:8080"
            />
            <p class="text-[11px] text-faint mt-1">
              пусто — соберётся из адреса машины и порта агента
            </p>
          </div>
        </div>

        <label class="flex items-center gap-2 text-sm cursor-pointer">
          <input v-model="saveCredentials" type="checkbox" class="accent-indigo-500" />
          Сохранить доступ у узла
        </label>
        <p class="text-[11px] text-faint -mt-2">
          пароль или ключ сохранятся в базе панели, чтобы не вводить их заново; для самой
          установки это не нужно
        </p>

        <label class="flex items-center gap-2 text-sm cursor-pointer">
          <input v-model="wgEnabled" type="checkbox" class="accent-indigo-500" />
          Подключить к приватной сети
        </label>

        <div v-if="wgEnabled" class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label class="label">Адрес и порт для других узлов</label>
            <input v-model="wgEndpoint" class="field font-mono" placeholder="1.2.3.4:51820" />
          </div>
          <div>
            <label class="label">Порт WireGuard</label>
            <input
              v-model.number="wgPort"
              type="number"
              min="1"
              max="65535"
              class="field font-mono"
            />
          </div>
        </div>
      </template>

      <!-- Идёт установка -->
      <div v-else-if="provisioning" class="py-10 text-center space-y-3">
        <Loader2 class="w-6 h-6 animate-spin mx-auto" style="color: var(--c-accent)" />
        <p class="text-sm">Ставим узел на {{ sshHost }}</p>
        <p class="text-xs text-dim">
          Идёт установка докера и агента. Это может занять до пятнадцати минут — не закрывайте
          вкладку.
        </p>
      </div>

      <!-- Готово -->
      <template v-else>
        <div class="flex items-center gap-2">
          <CheckCircle2 class="w-4 h-4" style="color: #22c55e" />
          <span class="text-sm font-medium">
            Узел «{{ provisionedNode?.name }}» подключён
          </span>
        </div>
        <p class="font-mono text-xs text-dim">{{ provisionedNode?.endpoint }}</p>
        <LogViewer
          :lines="provisionLog"
          height="20rem"
          title="Лог установки"
          @clear="provisionLog = []"
        />
      </template>
    </div>

    <p v-if="formError" class="text-xs mt-3" style="color: #f87171">{{ formError }}</p>

    <template #footer>
      <template v-if="provisionDone">
        <BaseButton size="sm" variant="primary" @click="close">Закрыть</BaseButton>
      </template>
      <template v-else>
        <BaseButton size="sm" :disabled="provisioning" @click="close">Отмена</BaseButton>
        <BaseButton
          size="sm"
          variant="primary"
          :loading="saving || provisioning"
          @click="submit"
        >
          <template v-if="isEdit">Сохранить</template>
          <template v-else-if="tab === 'ssh'">Установить и подключить</template>
          <template v-else>Добавить</template>
        </BaseButton>
      </template>
    </template>
  </BaseModal>
</template>
