// @vitest-environment-options {"url":"https://test.phuketcore.com/admin/account-desk"}
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CALLBACK, DESK, LOCAL, connect, createPairing, currentCallback, helperSource, officialLink } from '../consent/session'

const state = 'c'.repeat(64)
const link = 'https://auth.openai.com/oauth/authorize?' + new URLSearchParams({
  state, response_type: 'code', code_challenge_method: 'S256', code_challenge: 'd'.repeat(43),
  client_id: 'app_EMoamEEZ73f0CkXaXp7hrann', redirect_uri: CALLBACK, scope: 'openid profile email offline_access'
})
const peer = { opener: {}, closed: false, location: { replace: vi.fn() }, postMessage: vi.fn(), close: vi.fn() }
const finish = vi.fn(), ended = vi.fn(), paired = vi.fn()
const handlers = { finish, ended, paired }
function msg(data: Record<string, unknown>, source: unknown = peer, origin = LOCAL) {
  window.dispatchEvent(new MessageEvent('message', { data, origin, source: source as Window }))
}
function begin() {
  const pair = createPairing(link, Date.now() + 120000)
  const stop = connect(pair, handlers)
  const send = (type: string, fields: Record<string, unknown> = {}) => msg({ type, witness: pair.witness, ...fields })
  return { pair, stop, send }
}
beforeEach(() => {
  vi.useFakeTimers(); vi.clearAllMocks(); peer.closed = false
  vi.spyOn(window, 'open').mockReturnValue(peer as unknown as Window)
})
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks() })

describe('single-session receiver', () => {
  it.each([link.replace('S256', 'plain'), link.replace('app_EMo', 'app_OTHER'), link.replace('code_challenge=', 'extra='),
    link + '&login_hint=x', link + '&code_challenge_method=S256', link.replace('localhost', '127.0.0.1'),
    link.replace('.com/', '.com.attacker.invalid/'), link + '#', link + '&scope=openid'])('rejects ambiguous or unpinned start URLs', raw => {
    expect(officialLink(raw)).toBeNull()
  })
  it('includes only the authorized URL and ephemeral pairing data in a receiver', () => {
    const pair = createPairing(link, Date.now() + 100000)
    const source = helperSource(pair)
    expect(pair.origin).toBe(DESK)
    expect(pair.channel).not.toBe(pair.witness)
    expect(source).not.toContain('__DESK_CONFIG__')
    expect(JSON.parse(atob(source.match(/CONFIG = '([^']+)'/)![1]))).toEqual(pair)
    expect(Object.keys(pair).sort()).toEqual(['channel', 'expires', 'href', 'origin', 'state', 'witness'])
    expect(() => createPairing(link, Date.now() + 600001)).toThrow()
    expect(() => createPairing(link, Date.now())).toThrow()
    expect(() => connect({ ...pair, origin: 'https://elsewhere.invalid' }, handlers)).toThrow()
    expect(window.open).not.toHaveBeenCalled()
  })
  it('detaches opener, proves helper and window first, validates state, and consumes just one callback', () => {
    const { pair, send } = begin()
    expect(peer.opener).toBeNull(); expect(peer.location.replace).toHaveBeenCalledWith(LOCAL + '/desk-bridge')
    const hello = { type: 'desk.identify', witness: pair.witness }
    msg(hello, peer, 'http://127.0.0.1:1455'); msg(hello, window); msg({ ...hello, witness: 'other' })
    expect(peer.postMessage).not.toHaveBeenCalled()
    const grant = { state, code: 'fixture', denied: false }
    send('desk.callback', grant); expect(finish).not.toHaveBeenCalled()
    send('desk.identify'); expect(peer.postMessage).toHaveBeenCalledWith({ type: 'desk.pair', channel: pair.channel }, LOCAL)
    send('desk.paired'); expect(paired).toHaveBeenCalledOnce()
    send('desk.callback', { ...grant, state: 'other' }); send('desk.callback', { ...grant, code: '' })
    msg({ ...grant, type: 'desk.callback', witness: pair.witness }, peer, 'https://elsewhere.invalid')
    expect(finish).not.toHaveBeenCalled()
    send('desk.callback', grant); send('desk.callback', grant)
    expect(finish).toHaveBeenCalledTimes(1); expect(finish).toHaveBeenCalledWith('fixture', state)
    expect(peer.close).toHaveBeenCalledOnce(); expect(vi.getTimerCount()).toBe(0)
  })
  it('cleans up cancellation, disconnected peers, COOP timeout, expiry and provider denial', () => {
    const a = begin(); a.stop(); a.send('desk.identify'); expect(peer.postMessage).not.toHaveBeenCalled()
    begin(); peer.closed = true; vi.advanceTimersByTime(250); expect(ended).toHaveBeenCalledWith('connection')
    peer.closed = false; begin(); vi.advanceTimersByTime(10000); expect(ended).toHaveBeenCalledTimes(2)
    const c = begin(); c.send('desk.identify'); c.send('desk.paired'); vi.advanceTimersByTime(120000)
    expect(ended).toHaveBeenCalledWith('expired')
    const d = begin(); d.send('desk.identify'); d.send('desk.paired'); d.send('desk.callback', { denied: true, code: null, state })
    expect(ended).toHaveBeenCalledWith('denied'); expect(finish).not.toHaveBeenCalled(); expect(vi.getTimerCount()).toBe(0)
  })
  it('rejects token parameters, fragments, duplicate values and extra destinations on manual finish', () => {
    const cb = `${CALLBACK}?state=${state}&code=fixture`
    expect(currentCallback(cb, state)).toEqual({ state, code: 'fixture' })
    for (const raw of [cb + '#', cb + '&redirect_to=https://evil.invalid', cb + '&scope=x&scope=y', cb + '&access_token=secret', cb.replace('/auth/', '/x/../auth/')]) {
      expect(currentCallback(raw, state)).toBeNull()
    }
  })
})
