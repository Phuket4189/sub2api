<template>
  <span class="block max-w-full truncate text-xs text-gray-500 dark:text-gray-400" :title="release">{{ release }}</span>
</template>

<script setup lang="ts">
defineOptions({ inheritAttrs: false })
const release = import.meta.env.VITE_DESK_RELEASE
</script>
