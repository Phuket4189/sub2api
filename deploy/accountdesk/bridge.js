// Optional compatibility bridge for older SPA shells. Load from the host UI only.
// No credentials, storage, fetch, mutation of history, or background work.
(() => {
  'use strict'
  const deskPath = pathname => pathname === '/admin/account-desk' || pathname === '/admin/account-desk/settings'
  document.addEventListener('click', event => {
    if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.shiftKey || event.metaKey || event.altKey) return
    const anchor = event.composedPath().find(node => node instanceof HTMLAnchorElement)
    if (!anchor || anchor.hasAttribute('download') || (anchor.target && anchor.target !== '_self')) return
    const url = new URL(anchor.href, window.location.href)
    if (url.origin !== window.location.origin || !deskPath(url.pathname) || url.search || url.hash) return
    // The old router-link calls preventDefault at the bubble phase. Perform a document
    // navigation so the exact edge location, not the old embedded chunk, owns this page.
    event.preventDefault()
    event.stopPropagation()
    window.location.assign(url.pathname)
  }, true)
  window.addEventListener('popstate', () => {
    if (deskPath(window.location.pathname)) window.location.reload()
  })
})()
