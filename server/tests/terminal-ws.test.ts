import { createRequire } from 'node:module';
import { generateKeyPairSync } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import WebSocket from 'ws';

const { Server: SshServer } = createRequire(import.meta.url)('ssh2') as typeof import('ssh2');

const PASSWORD = 'terminal-ws-pass-123';
let app: Express;
let server: Server;
let dataDir: string;
let sshServer: InstanceType<typeof SshServer>;
let adminId = '';
let adminCookie = '';
let hostId = '';
let sshPort = 0;
let ptyInfo: { cols: number; rows: number } | null = null;
const windowChanges: Array<{ cols: number; rows: number }> = [];

interface ServerMessage {
  t?: string;
  data?: string;
  message?: string;
  reason?: string;
  code?: number;
  retryable?: boolean;
}

function waitFor(check: () => boolean, timeoutMs = 3000): Promise<void> {
  return new Promise((resolve, reject) => {
    const startedAt = Date.now();
    const tick = () => {
      if (check()) {
        resolve();
        return;
      }
      if (Date.now() - startedAt > timeoutMs) {
        reject(new Error('等待条件超时'));
        return;
      }
      setTimeout(tick, 20);
    };
    tick();
  });
}

function waitClose(ws: WebSocket): Promise<{ code: number; reason: string }> {
  return new Promise((resolve) => {
    ws.on('close', (code: number, reason: Buffer) => {
      resolve({ code, reason: reason.toString() });
    });
  });
}

function openTerminal(options: { cookie?: string; host?: string; key?: string }): WebSocket {
  const port = (server.address() as AddressInfo).port;
  const params = new URLSearchParams({
    hostId: options.host ?? hostId,
    key: options.key ?? 'test-tab',
  });
  return new WebSocket(`ws://127.0.0.1:${port}/ws/terminal?${params.toString()}`, {
    headers: options.cookie ? { cookie: options.cookie } : {},
  });
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-terminal-ws-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { attachTerminal } = await import('../src/realtime/terminal.js');
  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { sshService } = await import('../src/modules/ssh/service.js');

  const login = await request(app)
    .post('/api/auth/login')
    .send({ username: 'admin', password: PASSWORD });
  const cookies = login.headers['set-cookie'];
  const raw = Array.isArray(cookies) ? cookies[0] : cookies;
  if (!raw) throw new Error('登录没有返回 Cookie');
  adminCookie = raw.split(';')[0] ?? '';
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  const { privateKey } = generateKeyPairSync('rsa', {
    modulusLength: 2048,
    privateKeyEncoding: { type: 'pkcs1', format: 'pem' },
    publicKeyEncoding: { type: 'spki', format: 'pem' },
  });

  sshServer = new SshServer({ hostKeys: [privateKey] }, (client) => {
    client.on('authentication', (ctx) => {
      if (ctx.method === 'password' && ctx.username === 'tester' && ctx.password === 'pass') {
        ctx.accept();
      } else {
        ctx.reject();
      }
    });
    client.on('ready', () => {
      client.on('session', (accept) => {
        const session = accept();
        session.on('pty', (acceptPty, _rejectPty, info) => {
          ptyInfo = { cols: info.cols, rows: info.rows };
          acceptPty();
        });
        session.on('window-change', (acceptChange, _rejectChange, info) => {
          windowChanges.push({ cols: info.cols, rows: info.rows });
          acceptChange();
        });
        session.on('shell', (acceptShell) => {
          const stream = acceptShell();
          const bytes = Buffer.from('你好，终端\n', 'utf8');
          // 故意把一个三字节汉字拆在两个 chunk 里，验证服务端跨 chunk 拼接 UTF-8
          stream.write(bytes.subarray(0, 2));
          setTimeout(() => {
            if (!stream.destroyed) stream.write(bytes.subarray(2));
          }, 30);
          stream.on('data', (data: Buffer) => {
            stream.write(data);
          });
        });
      });
    });
  });

  await new Promise<void>((resolve) => sshServer.listen(0, '127.0.0.1', () => resolve()));
  sshPort = (sshServer.address() as AddressInfo).port;

  const host = sshService.createHost(adminId, {
    title: '测试终端',
    host: '127.0.0.1',
    port: sshPort,
    username: 'tester',
    authType: 'password',
    password: 'pass',
  });
  hostId = host.id;

  server = createServer(app);
  attachTerminal(server);
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
});

afterAll(async () => {
  const { closeTerminal } = await import('../src/realtime/terminal.js');
  await closeTerminal('test');
  await new Promise<void>((resolve) => server.close(() => resolve()));
  sshServer.close();
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('终端 WebSocket', () => {
  it('未登录时返回 4001 与错误信息', async () => {
    const ws = openTerminal({ key: 'unauth' });
    const messages: ServerMessage[] = [];
    const closed = waitClose(ws);
    ws.on('message', (raw) => messages.push(JSON.parse(raw.toString()) as ServerMessage));

    const result = await closed;
    expect(result.code).toBe(4001);
    const error = messages.find((item) => item.t === 'error');
    expect(error?.message).toContain('登录状态已失效');
    expect(error?.retryable).toBe(false);
  }, 15_000);

  it('跨站 Origin 的升级请求被拒绝', async () => {
    const port = (server.address() as AddressInfo).port;
    const status = await new Promise<number>((resolve, reject) => {
      const bad = new WebSocket(`ws://127.0.0.1:${port}/ws/terminal?hostId=${hostId}`, {
        headers: { cookie: adminCookie, origin: 'http://evil.example' },
      });
      bad.on('unexpected-response', (_req, res) => {
        const code = res.statusCode ?? 0;
        res.resume();
        bad.terminate();
        resolve(code);
      });
      bad.on('open', () => reject(new Error('跨站请求不应该升级成功')));
      bad.on('error', () => undefined);
    });
    expect(status).toBe(403);
  });

  it('主机不存在时返回 4004 与错误信息', async () => {
    const ws = openTerminal({ cookie: adminCookie, host: 'NO_SUCH_HOST', key: 'missing-host' });
    const messages: ServerMessage[] = [];
    const closed = waitClose(ws);
    ws.on('message', (raw) => messages.push(JSON.parse(raw.toString()) as ServerMessage));

    const result = await closed;
    expect(result.code).toBe(4004);
    const error = messages.find((item) => item.t === 'error');
    expect(error?.message).toContain('SSH 配置不存在');
    expect(error?.retryable).toBe(false);
  }, 15_000);

  it('连接终端：初始尺寸、UTF-8 分片拼接、输入回显', async () => {
    const ws = openTerminal({ cookie: adminCookie, key: 'tab-basic' });
    const messages: ServerMessage[] = [];
    const closed = waitClose(ws);
    ws.on('message', (raw) => {
      const message = JSON.parse(raw.toString()) as ServerMessage;
      messages.push(message);
    });

    await waitFor(() => ws.readyState === WebSocket.OPEN);
    ws.send(JSON.stringify({ t: 'resize', cols: 123, rows: 41 }));

    await waitFor(() => messages.some((item) => item.t === 'ready'));
    await waitFor(() =>
      messages
        .filter((item) => item.t === 'data')
        .map((item) => item.data ?? '')
        .join('')
        .includes('你好，终端'),
    );

    const output = messages
      .filter((item) => item.t === 'data')
      .map((item) => item.data ?? '')
      .join('');
    expect(output).not.toContain('\uFFFD');

    const lastSize = windowChanges.at(-1) ?? ptyInfo;
    expect(lastSize?.cols).toBe(123);
    expect(lastSize?.rows).toBe(41);

    ws.send(JSON.stringify({ t: 'input', data: 'echo hi\r' }));
    await waitFor(() => {
      const text = messages
        .filter((item) => item.t === 'data')
        .map((item) => item.data ?? '')
        .join('');
      return text.includes('echo hi');
    });

    ws.close(1000);
    const closeResult = await closed;
    expect(closeResult.code).toBe(1000);
  }, 15_000);

  it('同一 key 重连会替换旧连接', async () => {
    const first = openTerminal({ cookie: adminCookie, key: 'tab-reuse' });
    const firstMessages: ServerMessage[] = [];
    const firstClosed = waitClose(first);
    first.on('message', (raw) => firstMessages.push(JSON.parse(raw.toString()) as ServerMessage));
    await waitFor(() => firstMessages.some((item) => item.t === 'ready'));

    const second = openTerminal({ cookie: adminCookie, key: 'tab-reuse' });
    const secondMessages: ServerMessage[] = [];
    const secondClosed = waitClose(second);
    second.on('message', (raw) => secondMessages.push(JSON.parse(raw.toString()) as ServerMessage));
    await waitFor(() => secondMessages.some((item) => item.t === 'ready'));

    const old = await firstClosed;
    expect(old.code).not.toBe(4001);

    second.close();
    await secondClosed;
  }, 15_000);

  it('账号级关闭会发送 4001 关闭码和原因', async () => {
    const ws = openTerminal({ cookie: adminCookie, key: 'tab-revoked' });
    const messages: ServerMessage[] = [];
    const closed = waitClose(ws);
    ws.on('message', (raw) => messages.push(JSON.parse(raw.toString()) as ServerMessage));
    await waitFor(() => messages.some((item) => item.t === 'ready'));

    const { closeUserTerminals } = await import('../src/realtime/terminal.js');
    closeUserTerminals(adminId, 'password changed');

    const result = await closed;
    expect(result.code).toBe(4001);
    expect(messages.find((item) => item.t === 'close')?.reason).toBe('password changed');
  }, 15_000);
});
