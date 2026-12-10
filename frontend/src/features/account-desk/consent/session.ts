import { readAuthorizationLink, readCallback } from '../oauth'
import receiver from './receiver.py?raw'

export const DESK = 'https://test.phuketcore.com'
export const LOCAL = 'http://localhost:1455'
export const CALLBACK = `${LOCAL}/auth/callback`
const endpoint = 'https://auth.openai.com/oauth/authorize?'
const pins: Record<string, string> = {
  response_type: 'code', client_id: 'app_EMoamEEZ73f0CkXaXp7hrann', redirect_uri: CALLBACK,
  code_challenge_method: 'S256', scope: 'openid profile email offline_access'
}
const optional = ['id_token_add_organizations', 'codex_cli_simplified_flow']
const hex = /^[0-9a-f]{64}$/

export function officialLink(raw: string) {
  const verified = readAuthorizationLink(raw)
  if (!verified || !raw.startsWith(endpoint) || raw.includes('#') || raw.length > 4096 || !hex.test(verified.state)) return null
  const q = new URL(raw).searchParams
  if (Object.entries(pins).some(([k, v]) => q.get(k) !== v) || !/^[A-Za-z0-9_-]{43}$/.test(q.get('code_challenge') || '')) return null
  for (const k of q.keys()) {
    if (q.getAll(k).length !== 1 || !(Object.prototype.hasOwnProperty.call(pins, k) || ['state', 'code_challenge'].includes(k) || (optional.includes(k) && q.get(k) === 'true'))) return null
  }
  return verified
}

export function currentCallback(raw: string, state: string) {
  if (!raw.startsWith(CALLBACK + '?') || raw.length > 16384 || raw.includes('#')) return null
  const returned = readCallback(raw, state)
  if (!returned || !validCode(returned.code)) return null
  const q = new URL(raw).searchParams
  for (const k of q.keys()) if (!['code', 'state', 'scope', 'iss'].includes(k) || q.getAll(k).length !== 1) return null
  return returned
}

function validCode(code: unknown): code is string { return typeof code === 'string' && /^[!-~]{1,8192}$/.test(code) }
function randomKey() { return Array.from(crypto.getRandomValues(new Uint8Array(32)), n => n.toString(16).padStart(2, '0')).join('') }

export interface Pairing { origin: string; href: string; state: string; expires: number; witness: string; channel: string }
export function createPairing(href: string, expires: number): Pairing {
  const link = officialLink(href)
  if (window.location.origin !== DESK || !link || expires <= Date.now() || expires - Date.now() > 600_000) throw Error('Receiver unavailable')
  return { origin: DESK, ...link, expires, witness: randomKey(), channel: randomKey() }
}
export function helperSource(pair: Pairing) {
  return receiver.replace('__DESK_CONFIG__', btoa(JSON.stringify(pair)))
}

type Handlers = { paired(): void; ended(reason: 'connection' | 'denied' | 'expired'): void; finish(code: string, state: string): void }
export function connect(pair: Pairing, handlers: Handlers) {
  if (window.location.origin !== pair.origin || pair.origin !== DESK || Date.now() >= pair.expires) throw Error('Receiver unavailable')
  const peer = window.open('about:blank', '_blank')
  if (!peer) throw Error('Popup blocked')
  let phase: 'identifying' | 'pairing' | 'paired' = 'identifying'
  let closed = false
  let interval: ReturnType<typeof setInterval> | undefined
  const started = Date.now()
  function stop() {
    if (closed) return
    closed = true
    clearInterval(interval)
    window.removeEventListener('message', receive)
    if (phase !== 'identifying') peer?.postMessage({ type: 'desk.stop' }, LOCAL)
    peer?.close()
  }
  function end(reason: Parameters<Handlers['ended']>[0]) { stop(); handlers.ended(reason) }
  function receive(e: MessageEvent) {
    const d = e.data
    if (closed || e.origin !== LOCAL || e.source !== peer || !d || d.witness !== pair.witness) return
    if (Date.now() >= pair.expires) { end('expired'); return }
    if (d.type === 'desk.identify' && phase === 'identifying') {
      phase = 'pairing'
      peer?.postMessage({ type: 'desk.pair', channel: pair.channel }, LOCAL)
    } else if (d.type === 'desk.paired' && phase === 'pairing') {
      phase = 'paired'
      handlers.paired()
    } else if (d.type === 'desk.callback' && phase === 'paired' && d.state === pair.state) {
      if (d.denied === true && d.code === null) { end('denied'); return }
      if (d.denied !== false || !validCode(d.code)) return
      stop()
      handlers.finish(d.code, pair.state)
    }
  }
  try {
    // The desk retains its handle; even a different process on 1455 gets no opener.
    peer.opener = null
    window.addEventListener('message', receive)
    peer.location.replace(LOCAL + '/desk-bridge')
    interval = setInterval(() => {
      if (Date.now() >= pair.expires) { end('expired'); return }
      if (peer.closed || (phase !== 'paired' && Date.now() - started >= 10000)) { end('connection'); return }
      if (phase === 'identifying') peer.postMessage({ type: 'desk.identify' }, LOCAL)
    }, 250)
    return stop
  } catch (e) { stop(); throw e }
}
