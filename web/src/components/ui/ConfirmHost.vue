<script setup lang="ts">
import { computed } from 'vue'
import BaseModal from './BaseModal.vue'
import BaseButton from './BaseButton.vue'
import { useConfirmStore } from '@/stores/confirm'
import { AlertTriangle } from 'lucide-vue-next'

const store = useConfirmStore()

const canConfirm = computed(() => {
  const req = store.options?.requireText
  return !req || store.typed === req
})
</script>

<template>
  <BaseModal
    :model-value="store.open"
    width="26rem"
    @update:model-value="(v: boolean) => !v && store.respond(false)"
  >
    <template #title>
      <span class="flex items-center gap-2">
        <AlertTriangle v-if="store.options?.danger" class="w-4 h-4" style="color: #f87171" />
        {{ store.options?.title }}
      </span>
    </template>

    <p v-if="store.options?.text" class="text-sm text-dim whitespace-pre-line">
      {{ store.options.text }}
    </p>

    <label
      v-if="store.options?.checkbox"
      class="flex items-start gap-2 mt-4 text-sm cursor-pointer"
    >
      <input v-model="store.checked" type="checkbox" class="mt-0.5 accent-indigo-500" />
      <span>
        {{ store.options.checkbox.label }}
        <span v-if="store.options.checkbox.hint" class="block text-xs text-faint">
          {{ store.options.checkbox.hint }}
        </span>
      </span>
    </label>

    <div v-if="store.options?.requireText" class="mt-4">
      <label class="label">
        Введите <code class="font-mono">{{ store.options.requireText }}</code> для подтверждения
      </label>
      <input v-model="store.typed" class="field font-mono" autocomplete="off" />
    </div>

    <template #footer>
      <BaseButton size="sm" @click="store.respond(false)">
        {{ store.options?.cancelLabel ?? 'Отмена' }}
      </BaseButton>
      <BaseButton
        size="sm"
        :variant="store.options?.danger ? 'danger' : 'primary'"
        :disabled="!canConfirm"
        @click="store.respond(true)"
      >
        {{ store.options?.confirmLabel ?? 'Подтвердить' }}
      </BaseButton>
    </template>
  </BaseModal>
</template>
