<template>
  <section aria-labelledby="desk-consent-title" class="space-y-4" @keydown.esc.stop="$emit('close')">
    <h3 id="desk-consent-title" class="font-semibold text-gray-900 dark:text-white">{{ title }}</h3>
    <slot />
    <div class="flex flex-wrap justify-end gap-2"><slot name="footer" /></div>
  </section>
</template>
<script setup lang="ts">
defineProps<{ title: string; show?: boolean; showCloseButton?: boolean; closeOnEscape?: boolean }>()
defineEmits<{ close: [] }>()
</script>
