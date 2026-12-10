<template>
  <button type="button" class="inline-flex items-center gap-1 text-left disabled:cursor-wait" :disabled="disabled" @click="$emit('sort')">
    <span>{{ label }}</span>
    <span class="inline-flex h-5 w-4 flex-col items-center justify-center" aria-hidden="true">
      <svg class="h-2.5 w-2.5" :class="active && order === 'asc' ? 'text-primary-600 dark:text-primary-400' : 'text-gray-300 dark:text-dark-600'" fill="currentColor" viewBox="0 0 10 10"><path d="M5 2L1.5 6.5h7L5 2z" /></svg>
      <svg class="-mt-0.5 h-2.5 w-2.5" :class="active && order === 'desc' ? 'text-primary-600 dark:text-primary-400' : 'text-gray-300 dark:text-dark-600'" fill="currentColor" viewBox="0 0 10 10"><path d="M5 8L1.5 3.5h7L5 8z" /></svg>
    </span>
  </button>
</template>
<script setup lang="ts">
defineProps<{ label: string; active: boolean; order: 'asc' | 'desc'; disabled: boolean }>()
defineEmits<{ sort: [] }>()
</script>
