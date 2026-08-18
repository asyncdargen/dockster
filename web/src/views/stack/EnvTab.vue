<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Info, Save } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseCard from '@/components/ui/BaseCard.vue'
import KeyValueEditor from '@/components/ui/KeyValueEditor.vue'
import { api, errorMessage } from '@/api'
import type { EnvVar, Stack } from '@/api/types'
import { envScope } from '@/utils/envExpand'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{ stack: Stack }>()
const emit = defineEmits<{ saved: [] }>()

const toasts = useToastStore()
const saving = ref(false)
const env = ref<EnvVar[]>(copy())

/** Переменные пространства: на них ссылаются составные значения стека. */
const spaceEnv = ref<EnvVar[]>([])
const scope = computed(() => envScope(spaceEnv.value))

function copy(): EnvVar[] {
  return (props.stack.env ?? []).map((e) => ({ ...e }))
}

async function loadSpaceEnv(): Promise<void> {
  try {
    const sp = await api.spaces.get(props.stack.space_id)
    spaceEnv.value = sp.env ?? []
  } catch {
    spaceEnv.value = []
  }
}

// Локальную копию сбрасываем только при смене стека, чтобы polling не затирал правки
watch(
  () => props.stack.id,
  () => {
    env.value = copy()
    void loadSpaceEnv()
  },
  { immediate: true },
)

async function save(): Promise<void> {
  saving.value = true
  try {
    await api.stacks.update(props.stack.id, { env: env.value })
    toasts.success('Переменные сохранены')
    emit('saved')
  } catch (e) {
    toasts.error('Не удалось сохранить переменные', errorMessage(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseCard title="Переменные окружения стека">
    <template #actions>
      <BaseButton size="sm" variant="primary" :loading="saving" @click="save">
        <Save v-if="!saving" class="w-3.5 h-3.5" />
        Сохранить
      </BaseButton>
    </template>

    <div
      class="flex items-start gap-2 text-xs text-dim mb-3 px-3 py-2 rounded-lg"
      style="background-color: var(--c-surface-2)"
    >
      <Info class="w-3.5 h-3.5 mt-0.5 shrink-0" />
      <p>
        Переменные подставляются в compose-файл как <span class="font-mono">${KEY}</span> и
        передаются docker compose при каждом запуске. Переменные пространства применяются раньше и
        перекрываются этими. Снятая галочка выключает переменную: она остаётся здесь, но в стек не
        уходит — в режиме правки списком это строка, закомментированная
        <span class="font-mono">#</span>. Значение может ссылаться на другие переменные —
        <span class="font-mono">${DATABASE_HOST}:${DATABASE_PORT}</span> подставится перед запуском;
        в поле показан результат, кнопка рядом открывает исходную запись.
      </p>
    </div>

    <KeyValueEditor v-model="env" :scope="scope" />
  </BaseCard>
</template>
