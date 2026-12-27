import { createHash } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, relative, resolve, sep } from 'node:path';
import { fileURLToPath, URL } from 'node:url';

import vue from '@vitejs/plugin-vue';
import UnoCSS from 'unocss/vite';
import Icons from 'unplugin-icons/vite';
import { defineConfig, type Plugin } from 'vite';

const backend = process.env.HAVEN_BACKEND ?? 'http://127.0.0.1:5555';
const pkg = JSON.parse(readFileSync(new URL('./package.json', import.meta.url), 'utf8')) as {
  version: string;
};

function havenStartup(): Plugin {
  return {
    name: 'haven-startup',
    configureServer(server) {
      server.httpServer?.once('listening', () => {
        const address = server.httpServer?.address();
        const port =
          typeof address === 'object' && address ? address.port : server.config.server.port;
        console.log(`\n  Haven 前端已启动  http://localhost:${port}  →  后端 ${backend}\n`);
      });
    },
  };
}

function collectPrecacheFiles(outDir: string): string[] {
  const files: string[] = [];
  const walk = (dir: string) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      if (entry.name.startsWith('.')) continue;
      const full = join(dir, entry.name);
      if (entry.isDirectory()) {
        walk(full);
        continue;
      }
      if (!entry.isFile()) continue;
      const rel = relative(outDir, full).split(sep).join('/');
      // sw.js 自身和 index.html 不放进预缓存清单；sourcemap 只在非生产构建产生，也不预热
      if (rel === 'sw.js' || rel === 'index.html' || rel.endsWith('.map')) continue;
      files.push(rel);
    }
  };
  walk(outDir);
  return files.sort();
}

function havenServiceWorkerPrecache(): Plugin {
  let outDir = '';

  return {
    name: 'haven-service-worker-precache',
    apply: 'build',
    configResolved(config) {
      outDir = resolve(config.root, config.build.outDir);
    },
    closeBundle() {
      const swFile = join(outDir, 'sw.js');
      if (!existsSync(swFile)) return;

      const source = readFileSync(swFile, 'utf8');
      if (!source.includes('__HAVEN_SW_VERSION__') || !source.includes('__HAVEN_PRECACHE__')) {
        throw new Error('sw.js 缺少版本或预缓存占位符');
      }

      const files = collectPrecacheFiles(outDir);
      const indexFile = join(outDir, 'index.html');
      // 版本覆盖全部构建产物 + index.html：任意静态文件变化都会触发 SW 更新和旧缓存清理
      const hash = createHash('sha256');
      const versionFiles = [...files, 'index.html'];
      for (const rel of versionFiles) {
        const full = rel === 'index.html' ? indexFile : join(outDir, rel);
        hash.update(rel);
        hash.update('\0');
        if (existsSync(full)) hash.update(readFileSync(full));
        hash.update('\0');
      }
      const version = hash.digest('hex').slice(0, 12);
      const precacheUrls = files.map((rel) => `/${rel}`);

      const output = source
        .replaceAll('__HAVEN_SW_VERSION__', version)
        .replace('__HAVEN_PRECACHE__', () => JSON.stringify(precacheUrls));
      writeFileSync(swFile, output);
    },
  };
}

export default defineConfig(({ mode }) => ({
  plugins: [
    vue(),
    UnoCSS(),
    Icons({ compiler: 'vue3' }),
    havenStartup(),
    havenServiceWorkerPrecache(),
  ],
  define: {
    __APP_VERSION__: JSON.stringify(pkg.version),
  },
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    host: true,
    port: 5556,
    proxy: {
      '/api': { target: backend },
      // 图床公开直链（/i/<id>）也要走后端，否则会命中前端 SPA fallback
      '/i/': { target: backend },
      '/ws': { target: backend, ws: true },
    },
  },
  build: {
    outDir: 'dist',
    sourcemap: mode !== 'production',
    cssMinify: 'esbuild',
    chunkSizeWarningLimit: 1200,
    // SVG 一律输出成独立文件：作为 favicon 时 data URI 兼容性一般，
    // 独立文件也才能拿到内容哈希
    assetsInlineLimit: (filePath) => (filePath.endsWith('.svg') ? false : undefined),
  },
}));
