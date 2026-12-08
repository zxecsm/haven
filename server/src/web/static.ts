import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

import express, { type Express } from 'express';

import { getConfig } from '../config/index.js';
import { env } from '../config/env.js';
import { logger } from '../utils/logger.js';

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

  const baseIndex = readFileSync(indexFile, 'utf8');

  function renderIndex(): string {
    const config = getConfig();
    const hasCustom = Boolean(config.customHead.trim() || config.customBody.trim());
    let html = baseIndex;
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

  app.get('/index.html', (_req, res) => {
    res.setHeader('Cache-Control', 'no-cache');
    res.type('html').send(renderIndex());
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
    res.setHeader('Cache-Control', 'no-cache');
    res.type('html').send(renderIndex());
  });
}
