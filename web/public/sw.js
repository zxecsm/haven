const CACHE_VERSION = '__HAVEN_SW_VERSION__';
const PRECACHE_NAME = `haven-precache-${CACHE_VERSION}`;
const RUNTIME_NAME = 'haven-runtime';
const PRECACHE_URLS = __HAVEN_PRECACHE__;
const PRECACHE_URL_SET = new Set(PRECACHE_URLS);
const SHELL_URL = '/';

// 运行时缓存上限（预缓存单独存放，不参与淘汰）。
const MAX_RUNTIME_ENTRIES = 240;
const TRIM_DELAY = 1500;

let trimTimer = null;

function openPrecache() {
  return caches.open(PRECACHE_NAME);
}

async function trimRuntimeCache() {
  const cache = await caches.open(RUNTIME_NAME);
  const requests = await cache.keys();
  const overflow = requests.length - MAX_RUNTIME_ENTRIES;
  if (overflow <= 0) return;

  for (const request of requests.slice(0, overflow)) {
    await cache.delete(request);
  }
}

function scheduleTrim() {
  if (trimTimer) return;
  trimTimer = setTimeout(() => {
    trimTimer = null;
    void trimRuntimeCache();
  }, TRIM_DELAY);
}

async function handleNavigation(request) {
  try {
    const response = await fetch(request);
    const contentType = response.headers.get('content-type') || '';
    if (response.ok && contentType.includes('text/html')) {
      const html = await response.clone().text();
      // 开发模式下主动注销旧的 Service Worker，避免继续拦截 /src 模块
      if (html.includes('/src/main.ts')) {
        await self.registration.unregister().catch(() => undefined);
        return response;
      }
      const cache = await openPrecache();
      await cache.put(SHELL_URL, response.clone());
    }
    return response;
  } catch {
    const cache = await openPrecache();
    return (await cache.match(SHELL_URL)) || Response.error();
  }
}

async function precacheFirst(request, pathname) {
  const cache = await openPrecache();
  const cached = await cache.match(pathname);
  if (cached) return cached;

  const response = await fetch(request);
  if (response.ok) {
    await cache.put(pathname, response.clone());
  }
  return response;
}

async function runtimeCacheFirst(request) {
  const cache = await caches.open(RUNTIME_NAME);
  const cached = await cache.match(request);
  if (cached) return cached;

  const response = await fetch(request);
  if (response.status === 200) {
    await cache.put(request, response.clone());
    scheduleTrim();
  }
  return response;
}

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      const cache = await openPrecache();
      const urls = [...PRECACHE_URLS, SHELL_URL];
      // 全部静态资源预缓存成功后才激活，避免新版本缺资源
      try {
        await Promise.all(
          urls.map(async (url) => {
            const response = await fetch(url);
            if (!response.ok) {
              throw new Error(`预缓存失败: ${url} (${response.status})`);
            }
            await cache.put(url, response);
          }),
        );
      } catch (error) {
        await caches.delete(PRECACHE_NAME);
        throw error;
      }
      await self.skipWaiting();
    })(),
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(
        keys
          .filter(
            (key) => key.startsWith('haven-') && key !== PRECACHE_NAME && key !== RUNTIME_NAME,
          )
          .map((key) => caches.delete(key)),
      );
      await self.clients.claim();
      await trimRuntimeCache();
    })(),
  );
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') return;

  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/ws')) return;
  if (url.pathname === '/sw.js') return;
  // Range 请求（音视频拖动等）交给浏览器直接处理
  if (request.headers.has('range')) return;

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
    event.respondWith(handleNavigation(request));
    return;
  }

  // 构建产物和固定名静态文件（图标 / manifest / favicon）全部 cache-first
  if (PRECACHE_URL_SET.has(url.pathname)) {
    event.respondWith(precacheFirst(request, url.pathname));
    return;
  }

  // 其余同源 GET（例如用户上传的图片直链）走可淘汰的运行时缓存
  event.respondWith(runtimeCacheFirst(request));
});
