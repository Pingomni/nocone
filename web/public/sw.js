// The app is always read from the server: nothing here stores pages or data. This worker exists
// so the app can be installed, and so a lost connection shows a plain page instead of the
// browser's error.
const OFFLINE = '/offline.html'
const CACHE = 'offline-1'

self.addEventListener('install', event => {
  event.waitUntil(caches.open(CACHE).then(cache => cache.add(OFFLINE)).then(() => self.skipWaiting()))
})

self.addEventListener('activate', event => {
  event.waitUntil(
    caches.keys().then(keys => Promise.all(keys.filter(k => k !== CACHE).map(k => caches.delete(k)))).then(() => self.clients.claim()),
  )
})

self.addEventListener('fetch', event => {
  if (event.request.mode !== 'navigate') return
  event.respondWith(fetch(event.request).catch(() => caches.match(OFFLINE)))
})

// A notification arrives from the server through the browser's push service, sealed so that only
// this browser can read it.
self.addEventListener('push', event => {
  let n = {}
  try {
    n = event.data ? event.data.json() : {}
  } catch {
    n = { body: event.data ? event.data.text() : '' }
  }
  event.waitUntil(
    self.registration.showNotification(n.title || 'Network alert', {
      body: n.body || '',
      tag: n.tag || undefined,
      renotify: Boolean(n.tag),
      icon: '/icons/icon-192.png',
      badge: '/icons/badge-96.png',
      data: { path: typeof n.path === 'string' && n.path.startsWith('/') ? n.path : '/alerts' },
    }),
  )
})

// Selecting it brings the app forward at what the notification is about, opening it if needed.
self.addEventListener('notificationclick', event => {
  event.notification.close()
  const target = new URL(event.notification.data?.path || '/alerts', self.location.origin).href
  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(windows => {
      for (const w of windows) {
        if (new URL(w.url).origin === self.location.origin) {
          return w.focus().then(() => ('navigate' in w ? w.navigate(target) : undefined))
        }
      }
      return self.clients.openWindow(target)
    }),
  )
})
