<script setup lang="ts">
// padded обязан иметь значение по умолчанию: Vue приводит необъявленный boolean-проп
// к false, и без withDefaults тело карточки осталось бы вообще без отступов.
withDefaults(defineProps<{ title?: string; subtitle?: string; padded?: boolean }>(), {
  padded: true,
})
</script>

<template>
  <section class="card overflow-hidden">
    <header
      v-if="title || $slots.actions || $slots.header"
      class="flex items-center justify-between gap-3 px-4 py-3 border-b"
      style="border-color: var(--c-border)"
    >
      <div class="min-w-0">
        <slot name="header">
          <h2 class="text-sm font-semibold truncate">{{ title }}</h2>
          <p v-if="subtitle" class="text-xs text-dim truncate mt-0.5">{{ subtitle }}</p>
        </slot>
      </div>
      <div class="flex items-center gap-2 shrink-0"><slot name="actions" /></div>
    </header>
    <div :class="padded ? 'p-4' : ''">
      <slot />
    </div>
  </section>
</template>
