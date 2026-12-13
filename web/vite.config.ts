import { createHash } from 'node:crypto';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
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

function havenServiceWorkerVersion(): Plugin {
  let outDir = '';

  return {
    name: 'haven-service-worker-version',
    apply: 'build',
    configResolved(config) {
      outDir = resolve(config.root, config.build.outDir);
    },
    closeBundle() {
      const swFile = join(outDir, 'sw.js');
      if (!existsSync(swFile)) return;

      // 用构建产物 index.html 的内容做版本种子，内容和本次构建一一对应
      const indexFile = join(outDir, 'index.html');
      const seed = existsSync(indexFile) ? readFileSync(indexFile) : String(Date.now());
      const version = createHash('sha256').update(seed).digest('hex').slice(0, 12);
      const source = readFileSync(swFile, 'utf8');
      writeFileSync(swFile, source.replaceAll('__HAVEN_SW_VERSION__', version));
    },
  };
}

export default defineConfig(({ mode }) => ({
  plugins: [
    vue(),
    UnoCSS(),
    Icons({ compiler: 'vue3' }),
    havenStartup(),
    havenServiceWorkerVersion(),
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
