// The site also runs on plain HTTP. IndexedDB does not require a service worker.
// Only immutable DEM bytes and their logical keys belong here, never signed URLs.
const budget = 1024; // At most 192 MiB at the largest supported grid size.
let opening;

function connect() {
  if (!opening) opening = new Promise((resolve, reject) => {
    const request = indexedDB.open('collaborative-elevation', 1);
    request.onupgradeneeded = () => {
      request.result.createObjectStore('tiles');
      request.result.createObjectStore('access').createIndex('recent', 'time');
    };
    request.onblocked = () => {
      request.onsuccess = () => request.result.close();
      reject(new Error('高程缓存升级受阻'));
    };
    request.onerror = () => reject(request.error);
    request.onsuccess = () => {
      const db = request.result;
      db.onversionchange = () => { db.close(); opening = undefined; };
      resolve(db);
    };
  });
  return opening;
}

// Updating recency must not rewrite a 196 KB grid. Keep both stores atomic,
// including eviction when several tabs finish downloads together.
async function transaction(run) {
  const db = await connect();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(['tiles', 'access'], 'readwrite');
    const request = run(tx.objectStore('tiles'), tx.objectStore('access'));
    tx.oncomplete = () => resolve(request?.result);
    tx.onabort = () => reject(tx.error);
  });
}

function trim(tiles, access, limit, maxRemoval = Infinity) {
  const count = access.count();
  count.onsuccess = () => {
    let excess = Math.min(count.result - limit, maxRemoval);
    if (excess <= 0) return;
    const oldest = access.index('recent').openKeyCursor();
    oldest.onsuccess = () => {
      const cursor = oldest.result;
      if (!cursor) return;
      tiles.delete(cursor.primaryKey);
      access.delete(cursor.primaryKey);
      if (--excess > 0) cursor.continue();
    };
  };
}

export async function readElevation(key) {
  try {
    return await transaction((tiles, access) => {
      const read = tiles.get(key);
      read.onsuccess = () => {
        if (read.result) access.put({time:Date.now()}, key);
      };
      return read;
    });
  } catch {
    // Private browsing and storage policy must not prevent network loading.
    return undefined;
  }
}

export async function storeElevation(key, data) {
  try {
    await transaction((tiles, access) => {
      tiles.put(data, key);
      access.put({time:Date.now()}, key);
      trim(tiles, access, budget);
    });
  } catch (err) {
    if (err?.name === 'QuotaExceededError') {
      // The browser can impose a smaller quota. Make room for later writes.
      await transaction((tiles, access) => trim(tiles, access, 0, 16)).catch(() => {});
    }
  }
}
