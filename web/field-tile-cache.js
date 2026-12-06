// Shared by all field map workers on this origin. Only compressed server tiles are stored.
const byteLimit = 4 * 1024 ** 3
const stores = ['tiles', 'entries', 'usage']

function openCache() {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('aquasim-field-map-tiles', 1)
    request.onupgradeneeded = () => {
      const db = request.result
      db.createObjectStore('tiles')
      db.createObjectStore('entries').createIndex('lastUsed', 'lastUsed')
      db.createObjectStore('usage')
    }
    request.onerror = () => reject(request.error)
    request.onblocked = () => reject(new Error('Tile cache upgrade blocked'))
    request.onsuccess = () => {
      const db = request.result
      db.onversionchange = () => db.close()
      resolve(db)
    }
  })
}

function result(request) {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

// Keep tile payload, LRU record and byte counter consistent across tabs and interrupted writes.
async function transaction(db, names, action) {
  const tx = db.transaction(names, 'readwrite')
  const done = new Promise((resolve, reject) => {
    tx.oncomplete = resolve
    tx.onabort = () => reject(tx.error || new Error('Tile cache transaction aborted'))
  })
  try {
    const value = await action(tx)
    await done
    return value
  } catch (error) {
    try { tx.abort() } catch { /* already finished */ }
    await done.catch(() => {})
    throw error
  }
}

async function readTile(db, key) {
  return transaction(db, ['tiles', 'entries'], async tx => {
    const bytes = await result(tx.objectStore('tiles').get(key))
    if (bytes) tx.objectStore('entries').put({size: bytes.byteLength, lastUsed: Date.now()}, key)
    return bytes
  })
}

async function evict(tx, total, target) {
  const entries = tx.objectStore('entries')
  const tiles = tx.objectStore('tiles')
  const oldest = entries.index('lastUsed')
  while (total > target) {
    const cursor = await result(oldest.openCursor())
    if (!cursor) return 0
    total -= cursor.value.size
    tiles.delete(cursor.primaryKey)
    cursor.delete()
  }
  return total
}

async function writeTile(db, key, bytes) {
  return transaction(db, stores, async tx => {
    const entries = tx.objectStore('entries')
    if (await result(entries.getKey(key))) return
    const usage = tx.objectStore('usage')
    const total = await result(usage.get('bytes')) || 0
    const retained = await evict(tx, total, byteLimit - bytes.byteLength)
    tx.objectStore('tiles').put(bytes, key)
    entries.put({size: bytes.byteLength, lastUsed: Date.now()}, key)
    usage.put(retained + bytes.byteLength, 'bytes')
  })
}

async function freeQuota(db) {
  // Commit the deletions separately before retrying a browser quota failure.
  return transaction(db, stores, async tx => {
    const usage = tx.objectStore('usage')
    const total = await result(usage.get('bytes')) || 0
    if (!total) return false
    usage.put(await evict(tx, total, Math.max(0, total - 4 * 1024 ** 2)), 'bytes')
    return true
  })
}

export function serverTileLoader(etag, load) {
  const ready = openCache().catch(() => null)
  let retryWritesAfter = 0
  return async (z, x, y) => {
    const db = await ready
    if (!db) return load(z, x, y)
    const key = [etag, z, x, y]
    const cached = await readTile(db, key).catch(() => null)
    if (cached) return cached
    const bytes = await load(z, x, y)
    if (bytes?.byteLength && bytes.byteLength <= byteLimit && Date.now() >= retryWritesAfter) {
      try {
        await writeTile(db, key, bytes)
      } catch (error) {
        retryWritesAfter = Date.now() + 60_000
        if (error.name === 'QuotaExceededError' && await freeQuota(db).catch(() => false)) {
          try {
            await writeTile(db, key, bytes)
            retryWritesAfter = 0
          } catch { /* Keep serving this map even when the browser cannot store it. */ }
        }
      }
    }
    return bytes
  }
}
