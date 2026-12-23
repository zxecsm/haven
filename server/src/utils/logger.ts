import { createWriteStream, mkdirSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname } from 'node:path';

import { pino } from 'pino';
import type prettyFactory from 'pino-pretty';

import { appPath } from '../config/paths.js';
import { getConfig } from '../config/index.js';
import { env } from '../config/env.js';

const requireFromHere = createRequire(import.meta.url);

const base = {
  level: env.logLevel,
  base: { app: 'haven' },
  // Cookie / token 绝不进日志
  redact: {
    paths: [
      'req.headers.cookie',
      'req.headers.authorization',
      'res.headers["set-cookie"]',
      'res.headers.cookie',
      '*.password',
      '*.passwordHash',
      '*.token',
      '*.tokenKey',
      '*.receiveToken',
    ],
    censor: '[redacted]',
  },
};

function buildLogger() {
  if (env.nodeEnv === 'test' || env.logLevel === 'silent') return pino(base);

  if (!env.isProd) {
    // 开发环境直接用主线程 pretty 输出，避免 Windows 控制台里 worker 写入导致中文乱码
    const pretty = requireFromHere('pino-pretty') as typeof prettyFactory;
    const file = appPath('logs', 'haven.log');
    mkdirSync(dirname(file), { recursive: true });
    return pino(
      base,
      pino.multistream([
        {
          level: 'trace',
          stream: pretty({
            colorize: false,
            translateTime: 'SYS:HH:MM:ss',
            ignore: 'pid,hostname,app',
          }),
        },
        { level: 'trace', stream: createWriteStream(file, { flags: 'a' }) },
      ]),
    );
  }

  const targets: any[] = [
    {
      target: 'pino/file',
      options: { destination: 1 },
      level: 'trace',
    },
  ];

  targets.push({
    target: 'pino-roll',
    options: {
      file: appPath('logs', 'haven.log'),
      frequency: 'daily',
      size: `${getConfig().logs.maxFileMb}m`,
      mkdir: true,
      limit: { count: 60 },
    },
    level: 'trace',
  });

  return pino(base, pino.transport({ targets }));
}

export const logger = buildLogger();

/** 尽量刷新异步日志目标，避免退出前丢失最后的错误日志 */
export function flushLogger(timeoutMs = 1000): Promise<void> {
  return new Promise((resolve) => {
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve();
    };
    const timer = setTimeout(done, timeoutMs);
    timer.unref();
    try {
      logger.flush(done);
    } catch {
      done();
    }
  });
}
