// Only the shell and this build's static assets. Never intercept an API call.
const assets = {{assets}}
const version = 'knurlos-' + assets[0].split('/')[2]

self.addEventListener('install', event => event.waitUntil((async () => {
  const cache = await caches.open(version)
  // Omit credentials so the cached document has the public security policy.
  const page = await fetch('/', {cache: 'no-store', credentials: 'omit'})
  if (!page.ok || !(await page.clone().text()).includes(assets[0].substring(0, assets[0].lastIndexOf('/') + 1))) throw Error('version changed')
  await cache.addAll(assets)
  await cache.put('/', page)
  await self.skipWaiting()
})()))

self.addEventListener('activate', event => event.waitUntil((async () => {
  for (const key of await caches.keys()) if (key.startsWith('knurlos-') && key != version) await caches.delete(key)
  await self.clients.claim()
})()))

self.addEventListener('fetch', event => {
  const r = event.request, url = new URL(r.url)
  if (r.method != 'GET' || url.origin != location.origin) return
  if (r.mode == 'navigate' && url.pathname == '/') {
    event.respondWith(fetch(r, {signal: AbortSignal.timeout(3000)}).catch(() => caches.match('/', {cacheName: version})))
  } else if (assets.includes(url.pathname) && !url.search) {
    event.respondWith(caches.match(r, {cacheName: version}).then(saved => saved || fetch(r)))
  }
})

// A notification can only open the local panel. The panel requests current
// facts before it shows a status. One tag replaces an earlier warning.
self.addEventListener('push', event => {
  if (!event.data) return
  const msg = event.data.json()
  if (!msg.id || !msg.title || !msg.body) return
  const path = /^\/#(?:server|apps|home)(?:\/[a-z]+)?$/.test(msg.path) ? msg.path : '/'
  event.waitUntil(self.registration.showNotification(msg.title, {
    tag: msg.id, body: msg.body, data: {path},
    icon: assets.find(name => name.endsWith('/icon-192.png')),
  }))
})
self.addEventListener('notificationclick', event => {
  event.notification.close()
  const url = new URL(event.notification.data?.path ?? '/', self.location.origin)
  if (url.origin == self.location.origin) event.waitUntil(self.clients.openWindow(url.href))
})
