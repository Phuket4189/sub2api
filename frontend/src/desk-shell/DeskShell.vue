<template>
  <RouterView />
  <Toast />
  <AdminComplianceDialog />
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, watch, watchEffect } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import { useAppStore, useAuthStore, useAdminComplianceStore } from '@/stores'
import { resolveRouteDocumentTitle } from '@/router/title'
import { updateFavicon } from '@/utils/branding'
import Toast from '@/components/common/Toast.vue'
import AdminComplianceDialog from '@/components/admin/AdminComplianceDialog.vue'

const route = useRoute(), settings = useAppStore(), auth = useAuthStore(), compliance = useAdminComplianceStore()
watchEffect(() => { document.title = resolveRouteDocumentTitle(route, settings.siteName) })
watch(() => settings.siteLogo, logo => updateFavicon(logo), { immediate: true })
watch(() => auth.isAuthenticated && auth.isAdmin, valid => {
  if (!valid) location.replace(auth.isAuthenticated ? '/dashboard' : '/login')
})
function requireAcknowledgement(event: Event) { compliance.requireAcknowledgement((event as CustomEvent).detail || {}) }
onMounted(() => {
  window.addEventListener('admin-compliance-required', requireAcknowledgement)
  void settings.fetchPublicSettings()
  void compliance.fetchStatus().catch(() => { /* The API interceptor handles the compliance challenge. */ })
})
onBeforeUnmount(() => window.removeEventListener('admin-compliance-required', requireAcknowledgement))
</script>
