#!/usr/bin/env node
// Haven 跨平台工程命令入口（Windows / Linux / macOS 通用，无第三方依赖，Node 24+）。
// 用法：node scripts/tasks.mjs <target>
// 也可以：npm run <target>（根目录 package.json 已映射），或 `make <target>`（Linux/macOS 转发到这里）。
//
// 目标：
//   gen        重新生成 OpenAPI(Go/TS) 产物（生成文件需提交）
//   gen-check  重新生成并校验生成文件与提交一致
//   dev        启动 Go 后端（监听 5555）
//   dev-web    启动前端 Vite 开发服务器（5556，代理到 5555）
//   dev-all    同时启动后端与前端
//   test       go test ./...
//   lint       gofmt -l / go vet ./... / 前端 typecheck
//   web        仅构建前端（web/dist）
//   build      构建前端 → 复制到 backend/internal/web/public → 静态编译二进制
//   smoke      运行冒烟测试 scripts/smoke.mjs
//   bench      运行 Go benchmark（-benchmem）
//   vuln       govulncheck ./...
//   clean      清理 backend/bin 与 web/dist

import { spawn, spawnSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const BACKEND = join(ROOT, 'backend');
const WEB = join(ROOT, 'web');
const PUBLIC_DIR = join(BACKEND, 'internal', 'web', 'public');
const IS_WIN = process.platform === 'win32';
const EXE = IS_WIN ? '.exe' : '';
const GO_PROXY = process.env.GO_PROXY || 'https://goproxy.cn,direct';
const NPM = IS_WIN ? 'npm.cmd' : 'npm';
const NPX = IS_WIN ? 'npx.cmd' : 'npx';

function fail(message) {
  console.error(`\n[tasks] ${message}`);
  process.exit(1);
}

// 在 Windows 上 npm / npx 是 .cmd 包装脚本，直接 spawn 会失败；优先改用 node 调 npm-cli.js。
function spawnSpec(cmd, args) {
  if (!IS_WIN || !/\.(cmd|bat)$/i.test(cmd)) return { file: cmd, args, shell: false };
  const nodeDir = dirname(process.execPath);
  const cliName = /^npx/i.test(cmd) ? 'npx-cli.js' : 'npm-cli.js';
  const cli = join(nodeDir, 'node_modules', 'npm', 'bin', cliName);
  if (existsSync(cli)) return { file: process.execPath, args: [cli, ...args], shell: false };
  const line = [cmd, ...args].map((a) => (/[\s"]/.test(a) ? `"${a.replace(/"/g, '\\"')}"` : a)).join(' ');
  return { file: process.env.ComSpec || 'cmd.exe', args: ['/d', '/s', '/c', line], shell: false };
}

function run(cmd, args, { cwd = ROOT, env = {} } = {}) {
  const spec = spawnSpec(cmd, args);
  const result = spawnSync(spec.file, spec.args, {
    cwd,
    env: { ...process.env, ...env },
    stdio: 'inherit',
    shell: spec.shell,
  });
  if (result.error) fail(`无法执行 ${cmd}：${result.error.message}`);
  if (result.status !== 0) process.exit(result.status ?? 1);
}

function capture(cmd, args, { cwd = ROOT, env = {} } = {}) {
  const spec = spawnSpec(cmd, args);
  const result = spawnSync(spec.file, spec.args, {
    cwd,
    env: { ...process.env, ...env },
    encoding: 'utf8',
    shell: spec.shell,
  });
  if (result.error) fail(`无法执行 ${cmd}：${result.error.message}`);
  if (result.status !== 0) process.exit(result.status ?? 1);
  return result.stdout ?? '';
}

function goEnv() {
  return {
    CGO_ENABLED: process.env.CGO_ENABLED ?? '0',
    GOFLAGS: process.env.GOFLAGS ?? '-mod=mod',
    GOPROXY: process.env.GOPROXY ?? GO_PROXY,
  };
}

// ---------- 具体目标 ----------

function gen() {
  run('go', ['tool', 'oapi-codegen', '-config', '../api/oapi-codegen.yaml', '../api/openapi.yaml'], {
    cwd: BACKEND,
    env: goEnv(),
  });
  run(NPX, ['openapi-typescript', '../api/openapi.yaml', '-o', 'src/api/generated/schema.d.ts'], {
    cwd: WEB,
  });
}

function genCheck() {
  gen();
  const files = [
    'api/openapi.yaml',
    'backend/internal/httpapi/openapi/openapi.gen.go',
    'web/src/api/generated/schema.d.ts',
  ];
  const diff = spawnSync('git', ['diff', '--exit-code', '--', ...files], {
    cwd: ROOT,
    stdio: 'inherit',
  });
  if (diff.status !== 0) fail('生成文件与提交不一致，请运行 `npm run gen`（或 `make gen`）并提交');
}

function devBackend() {
  const dataDir = process.env.HAVEN_DATA_DIR || join(ROOT, 'app_data');
  const logLevel = process.env.LOG_LEVEL || 'debug';
  console.log(`[dev] 后端启动中  http://localhost:5555  HAVEN_DATA_DIR=${dataDir}  LOG_LEVEL=${logLevel}`);
  run('go', ['run', './cmd/haven', 'serve'], {
    cwd: BACKEND,
    env: { ...goEnv(), HAVEN_DATA_DIR: dataDir, LOG_LEVEL: logLevel },
  });
}

function devWeb() {
  console.log('[dev] 前端启动中  http://localhost:5556');
  run(NPM, ['--prefix', 'web', 'run', 'dev'], { cwd: ROOT });
}

function killChild(child) {
  if (!child || child.exitCode !== null || child.killed) return;
  if (IS_WIN) {
    // Windows 上 shell 子进程需要用 taskkill 连同其子孙一起结束
    spawnSync('taskkill', ['/pid', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
  } else {
    child.kill();
  }
}

function devAll() {
  const children = [];
  let shuttingDown = false;

  const shutdown = (code = 0) => {
    if (shuttingDown) return;
    shuttingDown = true;
    for (const c of children) killChild(c);
    process.exit(code);
  };
  process.on('SIGINT', () => shutdown(0));
  process.on('SIGTERM', () => shutdown(0));

  const spawnChild = (cmd, args, opts) => {
    const spec = spawnSpec(cmd, args);
    const child = spawn(spec.file, spec.args, {
      ...opts,
      stdio: 'inherit',
      shell: spec.shell,
    });
    child.on('error', (err) => {
      console.error(`[dev-all] 无法启动 ${cmd}：${err.message}`);
      shutdown(1);
    });
    child.on('exit', (code) => {
      if (!shuttingDown) {
        console.error(`[dev-all] ${cmd} 已退出（退出码 ${code ?? 0}），正在停止另一个进程`);
        shutdown(code ?? 0);
      }
    });
    children.push(child);
  };

  const dataDir = process.env.HAVEN_DATA_DIR || join(ROOT, 'app_data');
  const logLevel = process.env.LOG_LEVEL || 'debug';
  console.log(`[dev-all] 后端 http://localhost:5555 ，前端 http://localhost:5556`);
  spawnChild('go', ['run', './cmd/haven', 'serve'], {
    cwd: BACKEND,
    env: { ...process.env, ...goEnv(), HAVEN_DATA_DIR: dataDir, LOG_LEVEL: logLevel },
  });
  spawnChild(NPM, ['--prefix', 'web', 'run', 'dev'], { cwd: ROOT });
}

function test() {
  run('go', ['test', './...'], { cwd: BACKEND, env: goEnv() });
}

function lint() {
  const unformatted = capture('gofmt', ['-l', '.'], { cwd: BACKEND })
    .split(/\r?\n/)
    .filter(Boolean);
  if (unformatted.length) {
    fail(`需要 gofmt：\n  ${unformatted.join('\n  ')}`);
  }
  run('go', ['vet', './...'], { cwd: BACKEND, env: goEnv() });
  run(NPM, ['--prefix', 'web', 'run', 'typecheck'], { cwd: ROOT });
}

function web() {
  run(NPM, ['--prefix', 'web', 'run', 'build'], { cwd: ROOT });
}

function copyWebDist() {
  const dist = join(WEB, 'dist');
  if (!existsSync(dist)) fail('未找到 web/dist，请先执行前端构建');
  mkdirSync(PUBLIC_DIR, { recursive: true });
  for (const name of readdirSync(PUBLIC_DIR)) {
    if (name === '.gitkeep') continue;
    rmSync(join(PUBLIC_DIR, name), { recursive: true, force: true });
  }
  cpSync(dist, PUBLIC_DIR, { recursive: true, force: true });
  writeFileSync(join(PUBLIC_DIR, '.gitkeep'), '', { flag: 'a' });
}

function build() {
  web();
  copyWebDist();
  mkdirSync(join(BACKEND, 'bin'), { recursive: true });
  const out = join('bin', `haven${EXE}`);
  run(
    'go',
    ['build', '-trimpath', '-ldflags', '-s -w', '-o', out, './cmd/haven'],
    { cwd: BACKEND, env: goEnv() },
  );
  console.log(`built backend/${out.replace(/\\/g, '/')}`);
}

function smoke() {
  run(process.execPath, ['scripts/smoke.mjs'], { cwd: ROOT });
}

function bench() {
  run('go', ['test', './...', '-run', '^$', '-bench', '.', '-benchmem'], {
    cwd: BACKEND,
    env: goEnv(),
  });
}

function vuln() {
  run('go', ['vet', './...'], { cwd: BACKEND, env: goEnv() });
  const probe = spawnSync(IS_WIN ? 'where' : 'which', ['govulncheck'], { encoding: 'utf8' });
  if (probe.status !== 0) {
    console.log('govulncheck 未安装，跳过（安装：go install golang.org/x/vuln/cmd/govulncheck@latest）');
    return;
  }
  run('govulncheck', ['./...'], { cwd: BACKEND, env: goEnv() });
}

function clean() {
  rmSync(join(BACKEND, 'bin'), { recursive: true, force: true });
  rmSync(join(WEB, 'dist'), { recursive: true, force: true });
  console.log('已清理 backend/bin 与 web/dist');
}

const TARGETS = {
  gen,
  'gen-check': genCheck,
  dev: devBackend,
  'dev-web': devWeb,
  'dev-all': devAll,
  test,
  lint,
  web,
  build,
  smoke,
  bench,
  vuln,
  clean,
};

const target = process.argv[2];
if (!target || !TARGETS[target]) {
  console.error(`用法：node scripts/tasks.mjs <target>\n可用目标：${Object.keys(TARGETS).join(', ')}`);
  process.exit(target ? 1 : 0);
}
TARGETS[target]();
