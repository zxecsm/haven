import { readFileSync } from 'node:fs';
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

export default defineConfig(({ mode }) => ({
  plugins: [vue(), UnoCSS(), Icons({ compiler: 'vue3' }), havenStartup()],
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
  },
}));
