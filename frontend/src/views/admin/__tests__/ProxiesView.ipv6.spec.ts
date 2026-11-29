import { describe, expect, it } from 'vitest'
import { parseProxyBatch, parseProxyLine } from '@/utils/proxyImport'

describe('quick proxy import', () => {
  it.each([
    ['proxy.example.test:1080', 'socks5h', 'proxy.example.test', '', ''],
    ['proxy.example.test:1080:user:p%40ss', 'socks5h', 'proxy.example.test', 'user', 'p@ss'],
    ['user:p%40ss@proxy.example.test:1080', 'socks5h', 'proxy.example.test', 'user', 'p@ss'],
    ['user:p%40ss:proxy.example.test:1080', 'socks5h', 'proxy.example.test', 'user', 'p@ss'],
    ['hTTps://user:p%40ss@proxy.example.test:1080', 'https', 'proxy.example.test', 'user', 'p@ss'],
    ['http://proxy.example.test:1080', 'http', 'proxy.example.test', '', ''],
    ['[2001:db8::1]:1080', 'socks5h', '2001:db8::1', '', ''],
    ['[2001:db8::1]:1080:user:pass:word', 'socks5h', '2001:db8::1', 'user', 'pass:word'],
    ['u:p:[2001:db8::1]:1080', 'socks5h', '2001:db8::1', 'u', 'p'],
    ['socks5://u:p@[2001:db8::1]:1080', 'socks5', '2001:db8::1', 'u', 'p'],
    ['socks5h://u:p@[::1]:1080', 'socks5h', '::1', 'u', 'p'],
    ['user:p%broken:proxy.example.test:1080', 'socks5h', 'proxy.example.test', 'user', 'p%broken']
  ])('parses %s', (line, protocol, host, username, password) => {
    expect(parseProxyLine(line, 'socks5h')).toEqual({ protocol, host, port: 1080, username, password })
  })

  it.each(['ftp://example.test:21', 'http://2001:db8::1:1080', 'socks5://::1:1080',
    'proxy.test:0', 'proxy.test:65536', 'proxy.test:12x', 'http://example.test:80/path',
    'http://invalid host:80', '[::abc:::1]:1080', 'http://u:p:proxy.test:80', 'a:b@@host:80',
    'fd12:3456::1:1080', '2001:1:2:3:4:5:6:7:1080'
  ])('rejects %s', line => expect(parseProxyLine(line, 'http')).toBeNull())

  it('counts unique endpoints, ignores blank lines and retains distinct credentials', () => {
    const parsed = parseProxyBatch('proxy.test:1080:u:p\n\nhttps://u:p@PROXY.test:1080\nu:q:proxy.test:1080\ninvalid\n', 'http')
    expect(parsed).toMatchObject({ total: 4, valid: 2, duplicate: 1, invalid: 1 })
    expect(parsed.proxies.map(({ password }) => password)).toEqual(['p', 'q'])
  })
})
