import compression from 'compression';
import cookieParser from 'cookie-parser';
import express, { type Express } from 'express';
import helmet from 'helmet';
import { pinoHttp } from 'pino-http';
import { z } from 'zod';
import { zhCN } from 'zod/locales';

import { getConfig } from './config/index.js';
import { parseTrustProxy } from './config/env.js';
import { initDatabase } from './db/index.js';
import { attachUser } from './middleware/auth.js';
import { verifyOrigin } from './middleware/csrf.js';
import { errorHandler, notFoundApi } from './middleware/error.js';
import { apiLimiter } from './middleware/rateLimit.js';
import { requestId } from './middleware/requestId.js';
import { adminRoutes } from './modules/admin/routes.js';
import { requestMetrics } from './modules/admin/metrics.js';
import { authRoutes } from './modules/auth/routes.js';
import { bookmarkGroupRoutes, bookmarkRoutes } from './modules/bookmarks/routes.js';
import { chatRoutes } from './modules/chat/routes.js';
import { clipboardRoutes } from './modules/clipboard/routes.js';
import { collectAllQuarantineGarbage } from './modules/files/dispose.js';
import { fileRoutes } from './modules/files/routes.js';
import { imageRoutes, publicImageRoutes } from './modules/images/routes.js';
import { libraryRoutes } from './modules/library/routes.js';
import { musicRoutes } from './modules/music/routes.js';
import { noteRoutes } from './modules/notes/routes.js';
import { notebookRoutes } from './modules/notebooks/routes.js';
import { notificationRoutes } from './modules/notifications/routes.js';
import { notifyReceiveRoutes } from './modules/notifications/receive.js';
import { reminderRoutes } from './modules/reminders/routes.js';
import { searchRoutes } from './modules/search/routes.js';
import { publicShareRoutes, shareRoutes } from './modules/shares/routes.js';
import { publicApiRoutes } from './modules/publicapi/routes.js';
import { sshRoutes } from './modules/ssh/routes.js';
import { subsonicRoutes } from './modules/subsonic/routes.js';
import { systemRoutes } from './modules/system/routes.js';
import { markInterruptedTasks } from './modules/tasks/service.js';
import { taskRoutes } from './modules/tasks/routes.js';
import { uploadRoutes } from './modules/uploads/routes.js';
import { userRoutes } from './modules/user/routes.js';
import { wallpaperRoutes } from './modules/wallpapers/routes.js';
import { describeDevice } from './utils/device.js';
import { logger } from './utils/logger.js';
import { redactRecord, redactUrl } from './utils/redact.js';
import { mountWeb } from './web/static.js';

/** 参数校验默认消息启用 zod 官方简体中文语言包；schema 里手写的中文 message 不受影响 */
z.config(zhCN());

/** 需要按 Range 原样返回的媒体流路径：音乐音频、分享音频、聊天语音/附件 */
function isMediaStreamPath(path: string): boolean {
  if (path.startsWith('/api/music/stream/')) return true;
  if (path.startsWith('/api/music/video/')) return true;
  if (path === '/rest/stream' || path === '/rest/download') return true;
  if (path.startsWith('/api/public/shares/') && path.includes('/stream/')) return true;
  if (path.startsWith('/api/public/shares/') && path.includes('/video/')) return true;
  if (path.startsWith('/api/chat/file/')) return true;
  return false;
}

/** 静态资源不写访问日志：前端构建产物、图片、图标、PWA 文件 */
function isStaticAssetPath(path: string): boolean {
  return (
    path.startsWith('/assets/') ||
    path.startsWith('/icons/') ||
    path.startsWith('/images/') ||
    path === '/favicon.ico' ||
    path === '/manifest.json' ||
    path === '/manifest.webmanifest' ||
    path === '/sw.js'
  );
}

/** pino-http 序列化后的请求/响应对象只保留排查必需字段，避免每条日志塞进整套 headers */
type SerializedRequest = {
  id?: string;
  method?: string;
  url?: string;
  query?: Record<string, unknown>;
  params?: Record<string, unknown>;
  remoteAddress?: string;
  /** pino-std-serializers 附带的原始 req（Express 请求），其 ip 已经过 trust proxy 解析 */
  raw?: { ip?: string };
};

function hasKeys(value: unknown): value is Record<string, unknown> {
  return Boolean(value && typeof value === 'object' && Object.keys(value as object).length > 0);
}

function compactRequest(request: SerializedRequest): Record<string, unknown> {
  const compact: Record<string, unknown> = {
    id: request.id,
    method: request.method,
    url: redactUrl(request.url ?? ''),
  };
  if (hasKeys(request.query)) compact.query = redactRecord(request.query);
  if (hasKeys(request.params)) compact.params = redactRecord(request.params);
  // 优先用 req.ip：它已按 trust proxy 配置从 X-Forwarded-For 解析出真实客户端 IP；
  // remoteAddress 是 TCP 连接对端地址，反向代理下恒为代理自身，不能反映客户端
  const ip = request.raw?.ip ?? request.remoteAddress;
  if (ip) compact.ip = ip;
  return compact;
}

/**
 * 组装应用。
 * 因为初始管理员要做 Argon2 哈希，初始化是异步的，所以 createApp 也返回 Promise。
 */
export async function createApp(): Promise<Express> {
  await initDatabase();
  markInterruptedTasks();
  // 上次进程退出（或被取消）时留在删除隔离区里的目录：启动后顺手回收
  void collectAllQuarantineGarbage().catch((error) => {
    logger.warn({ err: error }, '删除隔离区清理失败');
  });

  const app = express();
  app.disable('x-powered-by');
  app.set('trust proxy', parseTrustProxy(getConfig().runtime.trustProxy));

  app.use(requestId);
  app.use(requestMetrics);
  app.use(
    pinoHttp({
      logger,
      genReqId(req) {
        return (req as { requestId?: string }).requestId ?? req.id;
      },
      // 只记录方法、路径、状态码这类有用信息，headers 一律不进日志
      serializers: {
        req(serialized) {
          return compactRequest(serialized as unknown as SerializedRequest);
        },
        res(serialized) {
          const response = serialized as unknown as Record<string, unknown>;
          return { statusCode: response.statusCode };
        },
      },
      customProps(req) {
        const user = (req as unknown as { user?: { id?: string } }).user;
        const props: Record<string, string> = {};
        if (user?.id) props.userId = user.id;
        // 设备信息只把简短标签提为顶层字段；原始 UA 截断后供展开详情核对
        const userAgent = (req.headers['user-agent'] ?? '').trim();
        if (userAgent) {
          props.device = describeDevice(userAgent);
          props.userAgent = userAgent.slice(0, 255);
        }
        return props;
      },
      autoLogging: {
        // 静态资源和媒体流请求量大且没有排查价值（媒体流错误仍会走 error 分支）
        ignore(req) {
          const path = req.url?.split('?')[0] ?? '';
          return isStaticAssetPath(path);
        },
      },
      customLogLevel(_req, res, err) {
        if (err || res.statusCode >= 500) return 'error';
        if (res.statusCode >= 400) return 'warn';
        return 'info';
      },
    }),
  );

  app.use(
    helmet({
      // 壁纸/音乐/头像可能是外链，资源策略定稿前先关 CSP
      contentSecurityPolicy: false,
      crossOriginEmbedderPolicy: false,
    }),
  );

  const jsonParser = express.json({ limit: '16mb' });
  app.use((req, res, next) => {
    // 笔记正文上限 200 万字符（中文约 6MB），导入还支持批量文件，由笔记路由单独配置更高的 JSON 限制
    if (req.path === '/api/notes' || req.path.startsWith('/api/notes/')) return next();
    return jsonParser(req, res, next);
  });
  app.use(express.urlencoded({ extended: false, limit: '5mb' }));
  app.use(express.text({ type: 'text/plain', limit: '64kb' }));
  app.use(cookieParser());

  // WebSocket 升级请求不经过 Express，这里的压缩只影响普通 HTTP
  app.use(
    compression({
      filter(req, res) {
        if (req.headers.upgrade) return false;
        // 音频流按 Range 分段返回原始字节：一旦被压缩就没有 Content-Length/Content-Range，
        // 浏览器只能整首下完再播，所以这里强制跳过压缩。
        if (isMediaStreamPath(req.path)) return false;
        return compression.filter(req, res);
      },
    }),
  );

  app.use(attachUser);

  // Subsonic 客户端走 /rest 的查询参数认证，不使用 Cookie / Origin 校验
  app.use('/rest', subsonicRoutes);

  // /api 统一限流 + 写操作 Origin 校验
  app.use('/api', apiLimiter);

  // 外部通知收信接口不需要 Cookie / Origin，必须在 CSRF 校验之前挂载
  app.use('/api/s', notifyReceiveRoutes);

  app.use('/api', verifyOrigin);

  app.use('/api/auth', authRoutes);
  app.use('/api/users', userRoutes);
  app.use('/api/notes', noteRoutes);
  app.use('/api/notebooks', notebookRoutes);
  app.use('/api/files', fileRoutes);
  app.use('/api/shares', shareRoutes);
  app.use('/api/public/shares', publicShareRoutes);
  app.use('/api/public', publicApiRoutes);
  app.use('/api/bookmarks', bookmarkRoutes);
  app.use('/api/bookmark-groups', bookmarkGroupRoutes);
  app.use('/api/wallpapers', wallpaperRoutes);
  app.use('/api/music', musicRoutes);
  app.use('/api/chat', chatRoutes);
  app.use('/api/notifications', notificationRoutes);
  app.use('/api/clipboard', clipboardRoutes);
  app.use('/api/reminders', reminderRoutes);
  app.use('/api/search', searchRoutes);
  app.use('/api/images', imageRoutes);
  app.use('/api/library', libraryRoutes);
  app.use('/api/ssh', sshRoutes);
  app.use('/api/uploads', uploadRoutes);
  app.use('/api/tasks', taskRoutes);
  app.use('/api/system', systemRoutes);
  app.use('/api/admin', adminRoutes);
  app.use('/i', publicImageRoutes);

  // API 404 只拦 /api，后面的静态资源和 SPA 回退不受影响
  app.use('/api', notFoundApi);

  mountWeb(app);
  app.use(errorHandler);

  return app;
}
