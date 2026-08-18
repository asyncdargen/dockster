<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { EditorView, basicSetup } from 'codemirror'
import { Compartment, EditorState } from '@codemirror/state'
import { yaml as yamlLang } from '@codemirror/lang-yaml'
import { oneDark } from '@codemirror/theme-one-dark'
import { useThemeStore } from '@/stores/theme'

const props = withDefaults(
  defineProps<{ modelValue: string; readonly?: boolean; height?: string }>(),
  { readonly: false, height: '60vh' },
)
const emit = defineEmits<{ 'update:modelValue': [string] }>()

const host = ref<HTMLDivElement | null>(null)
const theme = useThemeStore()

let view: EditorView | null = null
const themeComp = new Compartment()
const roComp = new Compartment()

// Светлая тема: минимальные правки поверх дефолта CodeMirror
const lightTheme = EditorView.theme({
  '&': { backgroundColor: 'transparent', color: 'var(--c-text)' },
  '.cm-gutters': {
    backgroundColor: 'transparent',
    color: 'var(--c-text-faint)',
    border: 'none',
  },
  '.cm-activeLine': { backgroundColor: 'rgba(99,102,241,0.06)' },
  '.cm-activeLineGutter': { backgroundColor: 'transparent' },
})

const darkPatch = EditorView.theme({
  '&': { backgroundColor: 'transparent' },
  '.cm-gutters': { backgroundColor: 'transparent', border: 'none' },
  '.cm-activeLineGutter': { backgroundColor: 'transparent' },
})

function themeExt() {
  return theme.theme === 'dark' ? [oneDark, darkPatch] : [lightTheme]
}

onMounted(() => {
  if (!host.value) return
  view = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: props.modelValue ?? '',
      extensions: [
        basicSetup,
        yamlLang(),
        EditorView.lineWrapping,
        themeComp.of(themeExt()),
        roComp.of([
          EditorState.readOnly.of(props.readonly),
          EditorView.editable.of(!props.readonly),
        ]),
        EditorView.updateListener.of((u) => {
          if (u.docChanged && !props.readonly) {
            emit('update:modelValue', u.state.doc.toString())
          }
        }),
      ],
    }),
  })
})

// Внешние изменения значения (например, из GUI-редактора сервисов)
watch(
  () => props.modelValue,
  (v) => {
    if (!view) return
    const cur = view.state.doc.toString()
    if (v === cur) return
    view.dispatch({ changes: { from: 0, to: cur.length, insert: v ?? '' } })
  },
)

watch(
  () => theme.theme,
  () => view?.dispatch({ effects: themeComp.reconfigure(themeExt()) }),
)

watch(
  () => props.readonly,
  (ro) =>
    view?.dispatch({
      effects: roComp.reconfigure([
        EditorState.readOnly.of(ro),
        EditorView.editable.of(!ro),
      ]),
    }),
)

onBeforeUnmount(() => {
  view?.destroy()
  view = null
})
</script>

<template>
  <div
    ref="host"
    class="rounded-lg overflow-hidden border"
    :style="{ height, borderColor: 'var(--c-border)', backgroundColor: 'var(--c-surface-2)' }"
  />
</template>
