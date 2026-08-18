<script setup lang="ts">
import { onBeforeUnmount, onMounted, watch } from 'vue'
import { X } from 'lucide-vue-next'

const props = withDefaults(
  defineProps<{
    modelValue: boolean
    title?: string
    width?: string
    closable?: boolean
  }>(),
  { width: '32rem', closable: true },
)

const emit = defineEmits<{ 'update:modelValue': [boolean] }>()

function close(): void {
  if (props.closable) emit('update:modelValue', false)
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape' && props.modelValue) close()
}

onMounted(() => document.addEventListener('keydown', onKey))
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKey)
  document.body.style.overflow = ''
})

watch(
  () => props.modelValue,
  (v) => {
    document.body.style.overflow = v ? 'hidden' : ''
  },
)
</script>

<template>
  <Teleport to="body">
    <div
      v-if="modelValue"
      class="fixed inset-0 z-50 flex items-start justify-center p-4 sm:p-8 overflow-y-auto"
      style="background: rgba(0, 0, 0, 0.55)"
      @mousedown.self="close"
    >
      <div
        class="card anim-in w-full my-auto shadow-2xl"
        :style="{ maxWidth: width, backgroundColor: 'var(--c-surface)' }"
        role="dialog"
        aria-modal="true"
      >
        <header
          class="flex items-center justify-between gap-3 px-4 py-3 border-b"
          style="border-color: var(--c-border)"
        >
          <h3 class="text-sm font-semibold truncate">
            <slot name="title">{{ title }}</slot>
          </h3>
          <button
            v-if="closable"
            class="p-1 rounded-md text-dim hover:opacity-70"
            aria-label="Закрыть"
            @click="close"
          >
            <X class="w-4 h-4" />
          </button>
        </header>
        <div class="p-4">
          <slot />
        </div>
        <footer
          v-if="$slots.footer"
          class="flex items-center justify-end gap-2 px-4 py-3 border-t"
          style="border-color: var(--c-border); background-color: var(--c-surface-2)"
        >
          <slot name="footer" />
        </footer>
      </div>
    </div>
  </Teleport>
</template>
