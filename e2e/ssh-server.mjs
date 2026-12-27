#!/usr/bin/env node
// 启动 E2E 使用的本地 fake SSH/SFTP 服务（Go）。
// 默认监听 127.0.0.1:2222，用户 test / testpass，SFTP 根目录映射到 <E2E_ROOT>/sftp-root。
// 用法：npm run e2e:ssh [-- -addr 127.0.0.1:2222]
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const e2eRoot = path.resolve(
  process.env.HAVEN_E2E_ROOT || path.join(os.tmpdir(), 'haven-e2e'),
);
const sftpRoot = path.join(e2eRoot, 'sftp-root');
const binDir = path.join(e2eRoot, 'bin');
const exe = process.platform === 'win32' ? 'sshserver.exe' : 'sshserver';
const binPath = path.join(binDir, exe);

fs.mkdirSync(sftpRoot, { recursive: true });
fs.mkdirSync(binDir, { recursive: true });

const build = spawnSync('go', ['build', '-o', binPath, '.'], {
  cwd: path.join(here, 'sshserver'),
  stdio: 'inherit',
  env: process.env,
});
if (build.error) {
  console.error(`[e2e:ssh] 无法执行 go build：${build.error.message}`);
  process.exit(1);
}
if (build.status !== 0) process.exit(build.status ?? 1);

const child = spawn(binPath, ['-root', sftpRoot, ...process.argv.slice(2)], {
  stdio: 'inherit',
  env: process.env,
});
const forward = (signal) => {
  try {
    child.kill(signal);
  } catch {
    // 忽略退出时的清理错误
  }
};
process.on('SIGINT', () => forward('SIGINT'));
process.on('SIGTERM', () => forward('SIGTERM'));
child.on('error', (err) => {
  console.error(`[e2e:ssh] 启动失败：${err.message}`);
  process.exit(1);
});
child.on('exit', (code) => process.exit(code ?? 0));
