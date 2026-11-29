import type { ProxyProtocol } from '@/types'

interface BatchProxy {
  protocol: ProxyProtocol
  host: string
  port: number
  username: string
  password: string
}

const protocols = new Set<ProxyProtocol>(['http', 'https', 'socks5', 'socks5h'])
const endpoint = /^(\[[0-9a-f:.]+\]|[^:@\s[\]/\\?#]+):(\d+)$/i
const endpointFirst = /^(\[[0-9a-f:.]+\]|[^:@\s[\]/\\?#]+):(\d+):([^:@]*):([^@]*)$/i
const credentialsFirst = /^([^:@]*):([^:@]*):(\[[0-9a-f:.]+\]|[^:@\s[\]/\\?#]+):(\d+)$/i

function decodeCredential(value: string): string {
  try {
    return decodeURIComponent(value.trim())
  } catch {
    return value.trim()
  }
}

function isIPv6Literal(value: string): boolean {
  try {
    new URL('http://[' + value + ']')
    return true
  } catch {
    return false
  }
}

function makeProxy(protocol: ProxyProtocol, host: string, rawPort: string, username = '', password = ''): BatchProxy | null {
  const port = Number(rawPort)
  if (port < 1 || port > 65535) return null
  if (host.startsWith('[')) {
    host = host.slice(1, -1)
    if (!isIPv6Literal(host)) return null
  }
  return { protocol, host, port, username: decodeCredential(username), password: decodeCredential(password) }
}

export function parseProxyLine(line: string, fallback: ProxyProtocol): BatchProxy | null {
  const input = line.trim()
  const scheme = /^([a-z][a-z0-9+.-]*):\/\//i.exec(input)
  const protocol = scheme ? scheme[1].toLowerCase() as ProxyProtocol : fallback
  if (!protocols.has(protocol)) return null
  const body = scheme ? input.slice(scheme[0].length) : input
  const at = body.lastIndexOf('@')
  if (at >= 0) {
    const address = endpoint.exec(body.slice(at + 1))
    const credentials = /^([^:@]*)(?::([^@]*))?$/.exec(body.slice(0, at))
    if (!address || !credentials || !(credentials[1].trim() || credentials[2]?.trim())) return null
    return makeProxy(protocol, address[1], address[2], credentials[1], credentials[2])
  }
  const address = endpoint.exec(body)
  if (address) return makeProxy(protocol, address[1], address[2])
  if (scheme) return null
  // An unbracketed IPv6 endpoint can also look like four colon-separated fields.
  if (/^[a-f0-9:.]+$/i.test(body) && (isIPv6Literal(body) || isIPv6Literal(body.slice(0, body.lastIndexOf(':'))))) return null

  // When both four-field forms match, Yumi gives host:port:user:password precedence.
  const forward = endpointFirst.exec(body)
  if (forward && (forward[3].trim() || forward[4].trim())) {
    const proxy = makeProxy(protocol, forward[1], forward[2], forward[3], forward[4])
    if (proxy) return proxy
  }
  const reverse = credentialsFirst.exec(body)
  if (reverse && (reverse[1].trim() || reverse[2].trim())) {
    return makeProxy(protocol, reverse[3], reverse[4], reverse[1], reverse[2])
  }
  return null
}

export function parseProxyBatch(input: string, protocol: ProxyProtocol) {
  const lines = input.split('\n').filter(line => line.trim())
  const proxies: BatchProxy[] = []
  const seen = new Set<string>()
  let invalid = 0
  let duplicate = 0
  for (const line of lines) {
    const proxy = parseProxyLine(line, protocol)
    if (!proxy) {
      invalid++
      continue
    }
    const key = JSON.stringify([proxy.host.toLowerCase(), proxy.port, proxy.username, proxy.password])
    if (seen.has(key)) {
      duplicate++
      continue
    }
    seen.add(key)
    proxies.push(proxy)
  }
  return { total: lines.length, valid: proxies.length, invalid, duplicate, proxies }
}
