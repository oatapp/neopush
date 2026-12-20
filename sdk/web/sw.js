// NeoPush Web Push Service Worker (RFC 8291 offline notifications)

self.addEventListener("push", (event) => {
  if (!event.data) return;
  let data = {};
  try {
    data = event.data.json();
  } catch {
    data = { title: "Notification", body: event.data.text() };
  }
  const title = data.title || "NeoPush";
  const options = {
    body: data.body || "",
    icon: data.image_url || undefined,
    tag: data.collapse_key || String(data.msg_id || ""),
    data: {
      msg_id: data.msg_id,
      task_id: data.task_id,
      deep_link: data.deep_link || "/",
    },
  };
  event.waitUntil(self.registration.showNotification(title, options));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const deepLink = event.notification.data?.deep_link || "/";
  event.waitUntil(clients.openWindow(deepLink));
});
