import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory } from 'vue-router'
import { makeDeskRouter } from '../navigation'

vi.mock('@/views/admin/AccountDeskView.vue', () => ({ default: { template: '<div>Desk</div>' } }))
vi.mock('@/views/admin/AccountDeskSettingsView.vue', () => ({ default: { template: '<div>Settings</div>' } }))
const desk = '/admin/account-desk'
describe('standalone desk navigation', () => {
  it('keeps both desk routes local but exits the shell for main-site links and programmatic navigation', async () => {
    const leave = vi.fn(), router = makeDeskRouter(createMemoryHistory('/'), () => ({ isAuthenticated: true, isAdmin: true }), leave)
    await router.push(desk)
    const wrapper = mount({ template: `<div><RouterLink to="${desk}/settings">Settings</RouterLink><RouterLink to="/admin/accounts?tab=oauth#list">Accounts</RouterLink><RouterView /></div>` }, {
      global: { plugins: [router] }
    })
    try {
      expect(router.currentRoute.value.matched[0].props.default).toEqual({ standaloneIntakeAvailable: true })
      expect(wrapper.text()).toContain('Desk'); expect(wrapper.get('a').attributes('href')).toBe(desk + '/settings')
      await wrapper.get('a').trigger('click'); await flushPromises()
      expect(router.currentRoute.value.name).toBe('AdminAccountDeskSettings'); expect(leave).not.toHaveBeenCalled()
      await wrapper.get('a[href="/admin/accounts?tab=oauth#list"]').trigger('click'); await flushPromises()
      expect(leave).toHaveBeenCalledWith('/admin/accounts?tab=oauth#list'); expect(router.currentRoute.value.name).toBe('AdminAccountDeskSettings')
      await router.replace('/login'); expect(leave).toHaveBeenLastCalledWith('/login')
      await router.push('/a/..//offsite.example'); expect(leave).toHaveBeenCalledTimes(2)
    } finally { wrapper.unmount() }
  })
  it.each([
    [false, false, '/login?redirect=%2Fadmin%2Faccount-desk%2Fsettings'], [true, false, '/dashboard']
  ] as const)('checks restored authentication and administrator role on a deep link', async (isAuthenticated, isAdmin, destination) => {
    const leave = vi.fn(), router = makeDeskRouter(createMemoryHistory('/'), () => ({ isAuthenticated, isAdmin }), leave)
    await router.push(desk + '/settings')
    expect(leave).toHaveBeenCalledWith(destination); expect(router.currentRoute.value.name).toBeUndefined()
  })
})
