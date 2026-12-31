// NeoPush Web Push Service Worker (v1.1)
// Handles RFC 8291 offline notifications and bridges displayed/clicked receipts
// back to the authenticated NeoPushClient WebSocket session (live postMessage or
// bounded IndexedDB queue flushed automatically on next connect).

const DB_NAME = "neopush_sw";
const STORE_NAME = "receipts";
const MAX_QUEUED_RECEIPTS = 200;

function openReceiptDB() {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, 1);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(STORE_NAME)) {
        db.createObjectStore(STORE_NAME, { autoIncrement: true });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

async function queueReceipt(receipt) {
  try {
    const db = await openReceiptDB();
    await new Promise((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, "readwrite");
      const store = tx.objectStore(STORE_NAME);
      store.add(receipt);
      const countReq = store.count();
      countReq.onsuccess = () => {
        const overflow = countReq.result - MAX_QUEUED_RECEIPTS;
        if (overflow > 0) {
          let removed = 0;
          const cursorReq = store.openCursor();
          cursorReq.onsuccess = () => {
            const cursor = cursorReq.result;
            if (cursor && removed < overflow) {
              cursor.delete();
              removed++;
              cursor.continue();
            }
          };
        }
      };
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    db.close();
  } catch {
    // Ignore IndexedDB errors in constrained contexts.
  }
}

async function flushQueuedReceipts() {
  try {
    const db = await openReceiptDB();
    const items = await new Promise((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, "readwrite");
      const store = tx.objectStore(STORE_NAME);
      const getAllReq = store.getAll();
      getAllReq.onsuccess = () => {
        const rows = getAllReq.result || [];
        store.clear();
        resolve(rows);
      };
      tx.onerror = () => reject(tx.error);
    });
    db.close();
    return items;
  } catch {
    return [];
  }
}

async function dispatchReceipt(msgId, taskId, eventType) {
  if (!msgId) return;
  const receipt = {
    type: "neopush:receipt",
    msg_id: String(msgId),
    task_id: String(taskId || "0"),
    event_type: eventType,
    timestamp_ms: Date.now(),
  };
  const windowClients = await clients.matchAll({ type: "window", includeUncontrolled: true });
  if (windowClients.length > 0) {
    for (const client of windowClients) {
      client.postMessage(receipt);
    }
    return;
  }
  await queueReceipt(receipt);
}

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
      source: data.source || "",
      deep_link: data.deep_link || "/",
    },
  };
  event.waitUntil(
    self.registration
      .showNotification(title, options)
      .then(() => dispatchReceipt(data.msg_id, data.task_id, "displayed"))
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const data = event.notification.data || {};
  const deepLink = data.deep_link || "/";
  event.waitUntil(
    Promise.all([
      dispatchReceipt(data.msg_id, data.task_id, "clicked"),
      clients.matchAll({ type: "window", includeUncontrolled: true }).then((windowClients) => {
        for (const client of windowClients) {
          if ("focus" in client) {
            return client.focus();
          }
        }
        return clients.openWindow(deepLink);
      }),
    ])
  );
});

self.addEventListener("message", (event) => {
  if (event.data?.type === "neopush:flush_receipts" && event.source) {
    event.waitUntil(
      flushQueuedReceipts().then((items) => {
        if (items.length > 0) {
          event.source.postMessage({ type: "neopush:receipts", items });
        }
      })
    );
  }
});
