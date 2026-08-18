<script setup lang="ts">
import { ref } from 'vue'
import { Check, CircleAlert, FileCode, Save } from 'lucide-vue-next'
import BaseButton from '@/components/ui/BaseButton.vue'
import BaseModal from '@/components/ui/BaseModal.vue'
import LoadingBlock from '@/components/ui/LoadingBlock.vue'
import YamlEditor from '@/components/ui/YamlEditor.vue'
import { api, errorMessage } from '@/api'
import type { RenderedCompose, ValidateResult } from '@/api/types'
import { useToastStore } from '@/stores/toasts'

const props = defineProps<{ stackId: number; modelValue: string; saving?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [string]; save: [] }>()

const toasts = useToastStore()

const validating = ref(false)
const result = ref<ValidateResult | null>(null)

const renderOpen = ref(false)
const renderLoading = ref(false)
const rendered = ref<RenderedCompose | null>(null)

async function validate(): Promise<void> {
  validating.value = true
  try {
    result.value = await api.stacks.validate(props.stackId, props.modelValue)
  } catch (e) {
    result.value = null
    toasts.error('Проверка не выполнена', errorMessage(e))
  } finally {
    validating.value = false
  }
}

async function showRendered(): Promise<void> {
  renderOpen.value = true
  renderLoading.value = true
  rendered.value = null
  try {
    rendered.value = await api.stacks.rendered(props.stackId)
  } catch (e) {
    toasts.error('Не удалось получить итоговый файл', errorMessage(e))
  } finally {
    renderLoading.value = false
  }
}
</script>

<template>
  <div class="space-y-3">
    <div class="flex items-center gap-2 flex-wrap">
      <BaseButton size="sm" variant="primary" :loading="saving" @click="emit('save')">
        <Save v-if="!saving" class="w-3.5 h-3.5" />
        Сохранить
      </BaseButton>
      <BaseButton size="sm" :loading="validating" @click="validate">
        <Check v-if="!validating" class="w-3.5 h-3.5" />
        Проверить
      </BaseButton>
      <BaseButton size="sm" variant="ghost" @click="showRendered">
        <FileCode class="w-3.5 h-3.5" />
        Показать итоговый файл
      </BaseButton>
      <span class="text-xs text-faint ml-auto">
        Файл разворачивается docker compose как проект стека
      </span>
    </div>

    <!-- Результат проверки -->
    <div
      v-if="result && result.valid"
      class="text-xs px-3 py-2 rounded-lg flex items-start gap-2"
      style="background: rgba(34, 197, 94, 0.12); color: #4ade80"
    >
      <Check class="w-3.5 h-3.5 mt-0.5 shrink-0" />
      <div>
        <p class="font-medium">Файл корректен</p>
        <p v-if="(result.services ?? []).length" class="font-mono mt-0.5">
          {{ (result.services ?? []).join(', ') }}
        </p>
      </div>
    </div>
    <div
      v-else-if="result"
      class="text-xs px-3 py-2 rounded-lg flex items-start gap-2"
      style="background: rgba(239, 68, 68, 0.12); color: #f87171"
    >
      <CircleAlert class="w-3.5 h-3.5 mt-0.5 shrink-0" />
      <pre class="whitespace-pre-wrap break-words font-mono">{{ result.error || 'Файл некорректен' }}</pre>
    </div>

    <YamlEditor
      :model-value="modelValue"
      height="60vh"
      @update:model-value="emit('update:modelValue', $event)"
    />

    <BaseModal v-model="renderOpen" title="Итоговый compose" width="56rem">
      <LoadingBlock v-if="renderLoading" />
      <div v-else-if="rendered" class="space-y-3">
        <YamlEditor :model-value="rendered.compose" :readonly="true" height="50vh" />
        <div v-if="rendered.env">
          <p class="label">Переменные, передаваемые compose</p>
          <pre
            class="font-mono text-xs p-3 rounded-lg overflow-auto max-h-60 whitespace-pre-wrap break-all"
            style="background-color: var(--c-surface-2); border: 1px solid var(--c-border)"
            >{{ rendered.env }}</pre
          >
        </div>
      </div>
      <p v-else class="text-xs text-dim">Нет данных</p>

      <template #footer>
        <BaseButton size="sm" @click="renderOpen = false">Закрыть</BaseButton>
      </template>
    </BaseModal>
  </div>
</template>
