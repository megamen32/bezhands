self.addEventListener('push', (event) => {
  let note = {};
  try { note = event.data.json(); } catch { /* the notification still tells to open the page */ }
  event.waitUntil(self.registration.showNotification(note.title || 'BezHands: нужен root', {
    body: note.body || 'Открой, чтобы ответить.', tag: note.tag || 'root', icon: 'icon-192.png', badge: 'icon-192.png',
  }));
});
self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  event.waitUntil((async () => {
    const open = await self.clients.matchAll({ type: 'window' });
    if (open.length) return open[0].focus();
    return self.clients.openWindow(self.registration.scope);
  })());
});
