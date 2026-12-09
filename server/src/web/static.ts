import { existsSync } from 'node:fs';
import { join } from 'node:path';

import express, { type Express, type Response } from 'express';

import { getConfig } from '../config/index.js';
import { env } from '../config/env.js';
import { logger } from '../utils/logger.js';
import { currentWebBuild } from './build.js';

/**
 * 生产环境：优先托管前端构建产物（web/dist 拷到 server/public）。
 * 开发环境：前端由 Vite 跑，这里只给一个提示页。
 */
export function mountWeb(app: Express): void {
  const indexFile = join(env.publicDir, 'index.html');

  if (!existsSync(indexFile)) {
    app.get('/', (_req, res) => {
      res.json({
        name: 'haven-server',
        hint: '前端开发请访问 Vite（默认 http://localhost:5556），API 前缀 /api，实时通道 /ws',
      });
    });
    logger.debug({ publicDir: env.publicDir }, '未找到前端产物，仅提供 API');
    return;
  }

  function renderIndex(): string | null {
    const build = currentWebBuild();
    if (!build) return null;

    let html = build.html;
    // 前端据此知道自己加载的是哪一版；服务端升级后通过 WS 对比这个 ID 提示刷新
    html = html.replace('</head>', `<meta name="haven-build" content="${build.id}">\n</head>`);

    const config = getConfig();
    const hasCustom = Boolean(config.customHead.trim() || config.customBody.trim());
    if (hasCustom) {
      const marker = '<meta name="haven-custom-code" content="1">';
      html = html.replace('</head>', `${marker}\n</head>`);
    }
    if (config.customHead.trim()) {
      html = html.replace('</head>', `${config.customHead}\n</head>`);
    }
    if (config.customBody.trim()) {
      html = html.replace('</body>', `${config.customBody}\n</body>`);
    }
    return html;
  }

  function sendIndex(res: Response): void {
    const html = renderIndex();
    if (!html) {
      res.status(503).type('text').send('前端构建不存在，请检查 HAVEN_PUBLIC_DIR');
      return;
    }
    res.setHeader('Cache-Control', 'no-cache');
    res.type('html').send(html);
  }

  app.get('/index.html', (_req, res) => {
    sendIndex(res);
  });

  app.use(
    express.static(env.publicDir, {
      index: false,
      etag: true,
      maxAge: env.isProd ? '7d' : 0,
      setHeaders(res, path) {
        if (
          path.endsWith('index.html') ||
          path.endsWith('sw.js') ||
          path.endsWith('manifest.json') ||
          path.endsWith('manifest.webmanifest')
        ) {
          res.setHeader('Cache-Control', 'no-cache');
        }
      },
    }),
  );

  // SPA 回退：非 /api 的 GET 全部交给前端路由
  app.get(/^(?!\/api).*/, (_req, res) => {
    sendIndex(res);
  });
}
