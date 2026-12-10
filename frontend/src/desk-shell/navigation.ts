import { createRouter, type RouterHistory } from 'vue-router'

const desk = '/admin/account-desk'
export function makeDeskRouter(history: RouterHistory, auth: () => { isAuthenticated: boolean; isAdmin: boolean },
  navigate: (path: string) => void) {
  const router = createRouter({ history, routes: [
    { path: desk, name: 'AdminAccountDesk', component: () => import('@/views/admin/AccountDeskView.vue'),
      props: { standaloneIntakeAvailable: true }, meta: { title: 'Account Desk', titleKey: 'nav.accountDesk' } },
    { path: `${desk}/settings`, name: 'AdminAccountDeskSettings', component: () => import('@/views/admin/AccountDeskSettingsView.vue'),
      meta: { title: 'Account operations settings', titleKey: 'nav.accountDeskSettings' } },
    // Links in the shared sidebar and programmatic push/replace all resolve here.
    { path: '/:pathMatch(.*)*', name: 'LeaveDesk', component: { render: () => null } }
  ] })
  router.beforeEach(to => {
    if (to.name === 'LeaveDesk') {
      const url = new URL(to.fullPath, location.origin)
      if (url.origin === location.origin && !url.pathname.startsWith('//')) navigate(url.pathname + url.search + url.hash)
      return false
    }
    const session = auth()
    if (!session.isAuthenticated) { navigate('/login?redirect=' + encodeURIComponent(to.path)); return false }
    if (!session.isAdmin) { navigate('/dashboard'); return false }
    return true
  })
  return router
}
