const { test } = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')
const { runInNewContext } = require('node:vm')
const source = readFileSync(join(__dirname, 'bridge.js'), 'utf8')

function shell() {
  const events = {}, assigned = []
  const location = { origin: 'https://example.test', href: 'https://example.test/admin/accounts', pathname: '/admin/accounts', assign: p => assigned.push(p), reload: () => assigned.push('reload') }
  class Anchor { constructor(href, target = '', download = false) { this.href = href; this.target = target; this.download = download } hasAttribute(k) { return k === 'download' && this.download } }
  runInNewContext(source, {
    URL, HTMLAnchorElement: Anchor,
    document: { addEventListener: (key, cb, capture) => { assert.equal(capture, true); events[key] = cb } },
    window: { location, addEventListener: (key, cb) => { events[key] = cb } }
  })
  function click(href, overrides = {}, target, download) {
    let prevented = false, stopped = false
    events.click({ button: 0, defaultPrevented: false, composedPath: () => [{},new Anchor(href,target,download)], preventDefault: () => {prevented=true}, stopPropagation: () => {stopped=true}, ...overrides })
    return prevented && stopped
  }
  return { click, events, assigned, location }
}

test('only exact desk routes become same-origin document navigations', () => {
  const h = shell()
  for (const path of ['/admin/account-desk','/admin/account-desk/settings']) {
    assert.equal(h.click(path), true); assert.equal(h.assigned.at(-1), path)
  }
  for (const path of ['/admin/accounts','/admin/cyber','/admin/account-desk-other','/api/v1/admin/account-desk','/v1/responses','https://outside.invalid/admin/account-desk']) {
    assert.equal(h.click(path), false)
  }
  assert.equal(h.assigned.length, 2)
})
test('modified clicks, downloads, new tabs, queries and hashes keep browser semantics', () => {
  const h = shell(), path = '/admin/account-desk'
  for (const o of [{ctrlKey:true},{metaKey:true},{altKey:true},{shiftKey:true},{button:1},{defaultPrevented:true},{composedPath:()=>[{}]}]) {
    assert.equal(h.click(path,o),false)
  }
  assert.equal(h.click(path,{},'_blank'),false); assert.equal(h.click(path,{},'',true),false)
  assert.equal(h.click(path+'?x=1'),false); assert.equal(h.click(path+'#anchor'),false)
  assert.deepEqual(h.assigned,[])
})
test('back/forward only hands off the two desk locations', () => {
  const h=shell(); h.events.popstate(); assert.deepEqual(h.assigned,[])
  h.location.pathname='/admin/account-desk'; h.events.popstate(); assert.deepEqual(h.assigned,['reload'])
})
