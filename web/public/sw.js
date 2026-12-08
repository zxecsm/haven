const CACHE_NAME = 'haven-static-v3';
// 缓存条目上限。构建产物和首页导航会被保留，优先淘汰运行时图片等资源。
const MAX_CACHE_ENTRIES = 240;
const TRIM_DELAY = 1500;

let trimTimer = null;

function isProtectedRequest(request) {
  const url = new URL(request.url);
  // 首页导航和大屏 / 图标等构建产物不参与淘汰，避免离线时缺资源
  return url.pathname === '/' || url.pathname.startsWith('/assets/');
}

async function trimCache() {
  const cache = await caches.open(CACHE_NAME);
  const requests = await cache.keys();
  const overflow = requests.length - MAX_CACHE_ENTRIES;
  if (overflow <= 0) return;

  let removed = 0;
  for (const request of requests) {
    if (removed >= overflow) break;
    if (isProtectedRequest(request)) continue;
    if (await cache.delete(request)) removed += 1;
  }
}

function scheduleTrim() {
  if (trimTimer) return;
  trimTimer = setTimeout(() => {
    trimTimer = null;
    void trimCache();
  }, TRIM_DELAY);
}

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(
        keys
          .filter((key) => key.startsWith('haven-') && key !== CACHE_NAME)
          .map((key) => caches.delete(key)),
      );
      await self.clients.claim();
      await trimCache();
    })(),
  );
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') return;

  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/ws')) return;

  // Vite 开发服务器模块不能走缓存，否则改完代码刷新还是旧页面
  if (
    url.pathname.startsWith('/src/') ||
    url.pathname.startsWith('/@vite/') ||
    url.pathname.startsWith('/@id/') ||
    url.pathname.startsWith('/node_modules/.vite/')
  ) {
    return;
  }

  if (request.mode === 'navigate') {
    event.respondWith(
      (async () => {
        try {
          const response = await fetch(request);
          // 开发模式下主动注销旧的 Service Worker，避免继续拦截 /src 模块
          const html = await response.clone().text();
          if (html.includes('/src/main.ts')) {
            await self.registration.unregister().catch(() => undefined);
          }

          const cache = await caches.open(CACHE_NAME);
          await cache.put('/', response.clone());
          scheduleTrim();
          return response;
        } catch {
          return (await caches.match('/')) || Response.error();
        }
      })(),
    );
    return;
  }

  event.respondWith(
    (async () => {
      const cached = await caches.match(request);
      if (cached) return cached;

      const response = await fetch(request);
      if (response.ok) {
        const cache = await caches.open(CACHE_NAME);
        await cache.put(request, response.clone());
        scheduleTrim();
      }
      return response;
    })(),
  );
});
