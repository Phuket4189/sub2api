import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import MihomoManagement from '../MihomoManagement.vue'
import type { MihomoStatus, MihomoTab } from '@/api/admin/mihomo'

const { getStatus, manage, probe } = vi.hoisted(() => ({ getStatus: vi.fn(), manage: vi.fn(), probe: vi.fn() }))
vi.mock('@/api/admin/mihomo', () => ({ getMihomoStatus: getStatus, manageMihomo: manage, testMihomoNode: probe }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key.split('.').pop() }) }))

const initial: MihomoStatus = {
  installed: true, running: true, busy: false, phase: 'running', endpoint: 'http://127.0.0.1:17890',
  nodes: 1, selected: '', rules: [], dynamic_items: [{ name: 'route-a', id: 'd-a' }],
  subscription_items: [{ id: 's-a', name: 'Feed', label: '', display_url: 'feed.example', disabled: false, node_count: 1 }],
  node_states: [{ name: 'node-a', display_name: 'Node A', state: 'active', dynamic: false, subscription_ids: ['s-a'] }]
}
const open = (section: MihomoTab) => mount(MihomoManagement, {
  props: { section }, global: { stubs: {
    Icon: true,
    BaseDialog: { props: ['show'], template: '<section v-if="show"><slot /><slot name="footer" /></section>' },
    ConfirmDialog: { props: ['show'], emits: ['confirm'], template: '<button v-if="show" @click="$emit(\'confirm\')">accept</button>' }
  } }
})
let wrapper: ReturnType<typeof open>
const click = async (label: string) => {
  const button = wrapper.findAll('button').find(item => item.text() === label)
  expect(button).toBeDefined()
  await button!.trigger('click')
  await flushPromises()
}
beforeEach(() => {
  vi.clearAllMocks()
  getStatus.mockResolvedValue(initial)
  manage.mockResolvedValue(initial)
})
afterEach(() => wrapper?.unmount())

describe('proxy source and kernel management', () => {
  it('submits subscriptions and retains the form when a source fails', async () => {
    wrapper = open('subscriptions')
    await flushPromises()
    await click('addSubscription')
    await wrapper.get('textarea').setValue('https://feed-a.example/file\nhttps://feed-b.example/sub')
    manage.mockRejectedValueOnce({ message: 'Unavailable source' })
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(manage).toHaveBeenCalledWith({ action: 'subscription_add', name: '', subscriptions: ['https://feed-a.example/file', 'https://feed-b.example/sub'] })
    expect(wrapper.get('textarea').element.value).toContain('feed-a')
    expect(wrapper.text()).toContain('Unavailable source')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(false)
  })

  it('only removes dynamic sources after confirmation', async () => {
    wrapper = open('dynamic')
    await flushPromises()
    await click('delete')
    expect(manage).not.toHaveBeenCalled()
    await click('accept')
    expect(manage).toHaveBeenCalledWith({ action: 'dynamic_delete/d-a' })
  })

  it('shows a real measured latency and submits the selected node', async () => {
    wrapper = open('nodes')
    probe.mockResolvedValue({ success: true, latency_ms: 17 })
    await flushPromises()
    await click('test')
    expect(probe).toHaveBeenCalledWith('node-a')
    expect(wrapper.text()).toContain('17 ms')
    await click('use')
    expect(manage).toHaveBeenCalledWith({ action: 'select/node-a' })
  })

  it('preserves unsaved rules while refreshing and sends the ordered list', async () => {
    wrapper = open('kernel')
    await flushPromises()
    await wrapper.get('textarea').setValue('DOMAIN,example.test,DIRECT\nMATCH,REJECT')
    await wrapper.get('button[title="refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('textarea').element.value).toContain('example.test')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(manage).toHaveBeenCalledWith({ action: 'rules', rules: ['DOMAIN,example.test,DIRECT', 'MATCH,REJECT'] })
  })
})
