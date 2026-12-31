#!/usr/bin/env node
// Haven 跨平台工程命令入口（Windows / Linux / macOS 通用，无第三方依赖，Node 24+）。
// 用法：node scripts/tasks.mjs <target>
// 也可以：npm run <target>（根目录 package.json 已映射），或 `make <target>`（Linux/macOS 转发到这里）。
//
// 目标：
//   gen        重新生成 OpenAPI(Go/TS) 产物（生成文件需提交）
//   gen-check  重新生成并校验生成文件与提交一致
//   dev        启动 Go 后端（监听 5555，Go 代码变更自动重编译并重启）
//   dev-web    启动前端 Vite 开发服务器（5556，代理到 5555）
//   dev-all    同时启动后端与前端（后端同样自动重启）
//   test       go test ./...
//   lint       gofmt -l / go vet ./... / 前端 typecheck
//   web        仅构建前端（web/dist）
//   build      构建前端 → 复制到 backend/internal/web/public → 静态编译二进制
//   smoke      运行冒烟测试 scripts/smoke.mjs
//   seed-demo  运行已构建二进制的 seed-demo（需先 build）
//   bench      运行 Go benchmark（-benchmem）
//   vuln       govulncheck ./...
//   clean      清理 backend/bin 与 web/dist

import { spawn, spawnSync } from 'node:child_process';
import {
  cpSync,
  existsSync,
  mkdirSync,
  readdirSync,
  renameSync,
  rmSync,
  watch,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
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

function killChild(child) {
  if (!child || child.exitCode !== null || child.killed) return;
  if (IS_WIN) {
    // Windows 上 shell 子进程需要用 taskkill 连同其子孙一起结束
    spawnSync('taskkill', ['/pid', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
  } else {
    child.kill();
  }
}

function stopChild(child) {
  return new Promise((resolveDone) => {
    if (!child || child.exitCode !== null) {
      resolveDone();
      return;
    }
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolveDone();
    };
    const timer = setTimeout(() => {
      if (child.exitCode === null && !IS_WIN) {
        try {
          child.kill('SIGKILL');
        } catch {}
      }
      done();
    }, 5000);
    timer.unref?.();
    child.once('exit', done);
    killChild(child);
  });
}

function removeFileSafely(path) {
  if (!path) return;
  try {
    rmSync(path, { force: true });
  } catch {}
}

// 开发模式后端：先编译到系统临时目录，再运行；监听 Go 源文件变化后自动重编译并重启。
// 编译失败时保留旧进程继续运行；编译成功才替换旧进程，避免端口占用和 Windows 上覆盖正在运行的 exe。
function createBackendDev(label) {
  const prefix = `[${label}]`;
  const env = {
    ...process.env,
    ...goEnv(),
    HAVEN_DATA_DIR: process.env.HAVEN_DATA_DIR || join(ROOT, 'app_data'),
    LOG_LEVEL: process.env.LOG_LEVEL || 'debug',
  };
  // 固定编译输出路径：Windows 防火墙按可执行文件路径记录规则，
  // 每次重编译都换文件名（或换 PID 目录）会导致每次都重新弹窗询问网络权限。
  const binDir = join(tmpdir(), 'haven-dev');
  const stableBin = join(binDir, `haven-dev${EXE}`);
  const nextBin = join(binDir, `haven-dev.next${EXE}`);
  let child = null;
  let watcher = null;
  let debounceTimer = null;
  let pendingReason = null;
  let restarting = false;
  let shuttingDown = false;

  function build() {
    mkdirSync(binDir, { recursive: true });
    removeFileSafely(nextBin);
    const result = spawnSync('go', ['build', '-o', nextBin, './cmd/haven'], {
      cwd: BACKEND,
      env,
      stdio: 'inherit',
    });
    if (result.error) {
      console.error(`${prefix} 无法执行 go build：${result.error.message}`);
      return '';
    }
    return result.status === 0 ? nextBin : '';
  }

  // 先编译到 next，停掉旧进程后再替换到固定路径，避免 Windows 上覆盖正在运行的 exe。
  function promote(next) {
    try {
      removeFileSafely(stableBin);
      renameSync(next, stableBin);
      return stableBin;
    } catch (err) {
      console.error(`${prefix} 替换开发二进制失败：${err.message}`);
      return next;
    }
  }

  function spawnServer(bin) {
    const proc = spawn(bin, ['serve'], { cwd: BACKEND, env, stdio: 'inherit' });
    child = proc;
    proc.on('error', (err) => {
      console.error(`${prefix} 后端启动失败：${err.message}`);
      if (child === proc) child = null;
    });
    proc.on('exit', (code, signal) => {
      const expected = child !== proc;
      if (child === proc) child = null;
      if (!shuttingDown && !expected) {
        const detail = signal ? `信号 ${signal}` : `退出码 ${code ?? 0}`;
        console.error(`${prefix} 后端进程已退出（${detail}），等待下次代码变更自动重启`);
      }
    });
  }

  function isRelevant(filename) {
    if (!filename) return true;
    const rel = String(filename).replace(/\\/g, '/');
    if (rel.startsWith('bin/') || rel.includes('/bin/')) return false;
    const base = rel.slice(rel.lastIndexOf('/') + 1);
    if (base.endsWith('_test.go')) return false;
    return base.endsWith('.go') || base === 'go.mod' || base === 'go.sum' || base === 'go.work';
  }

  function scheduleRestart(reason) {
    if (shuttingDown) return;
    if (debounceTimer) clearTimeout(debounceTimer);
    debounceTimer = setTimeout(() => {
      debounceTimer = null;
      void restart(reason);
    }, 300);
  }

  async function restart(reason) {
    if (shuttingDown) return;
    if (restarting) {
      pendingReason = reason;
      return;
    }
    restarting = true;
    const startedAt = Date.now();
    console.log(`${prefix} 检测到改动（${reason}），正在重新编译后端…`);
    const built = build();
    if (!built) {
      console.error(`${prefix} 编译失败，当前进程保持不变；修复保存后会自动重试`);
      restarting = false;
      if (pendingReason && !shuttingDown) {
        const nextReason = pendingReason;
        pendingReason = null;
        scheduleRestart(nextReason);
      }
      return;
    }
    if (shuttingDown) {
      removeFileSafely(built);
      restarting = false;
      return;
    }
    const oldChild = child;
    child = null;
    if (oldChild) await stopChild(oldChild);
    if (shuttingDown) {
      removeFileSafely(built);
      restarting = false;
      return;
    }
    spawnServer(promote(built));
    console.log(`${prefix} 后端已重启（${Date.now() - startedAt} ms）`);
    restarting = false;
    if (pendingReason && !shuttingDown) {
      const nextReason = pendingReason;
      pendingReason = null;
      scheduleRestart(nextReason);
    }
  }

  function startWatcher() {
    try {
      watcher = watch(BACKEND, { recursive: true }, (_event, filename) => {
        if (shuttingDown || !isRelevant(filename)) return;
        scheduleRestart(filename ? String(filename).replace(/\\/g, '/') : '后端文件变更');
      });
    } catch (err) {
      console.error(`${prefix} 无法监听后端文件变化：${err.message}`);
    }
  }

  return {
    start() {
      const displayPort = env.PORT || '5555';
      console.log(
        `${prefix} 后端启动中  http://localhost:${displayPort}  HAVEN_DATA_DIR=${env.HAVEN_DATA_DIR}  LOG_LEVEL=${env.LOG_LEVEL}`,
      );
      const bin = build();
      if (bin) {
        spawnServer(promote(bin));
      } else {
        console.error(`${prefix} 初始编译失败，等待代码修复后自动重启`);
      }
      startWatcher();
    },
    close() {
      if (shuttingDown) return;
      shuttingDown = true;
      if (debounceTimer) clearTimeout(debounceTimer);
      if (watcher) {
        try {
          watcher.close();
        } catch {}
      }
      if (child) {
        killChild(child);
        child = null;
      }
      removeFileSafely(stableBin);
      removeFileSafely(nextBin);
    },
  };
}

function devBackend() {
  const backend = createBackendDev('dev');
  const shutdown = (code = 0) => {
    backend.close();
    process.exit(code);
  };
  process.on('SIGINT', () => shutdown(0));
  process.on('SIGTERM', () => shutdown(0));
  process.on('exit', () => backend.close());
  backend.start();
}

function devWeb() {
  console.log('[dev] 前端启动中  http://localhost:5556');
  run(NPM, ['--prefix', 'web', 'run', 'dev'], { cwd: ROOT });
}

function devAll() {
  const backend = createBackendDev('dev-all');
  let webChild = null;
  let shuttingDown = false;

  const shutdown = (code = 0) => {
    if (shuttingDown) return;
    shuttingDown = true;
    backend.close();
    killChild(webChild);
    process.exit(code);
  };
  process.on('SIGINT', () => shutdown(0));
  process.on('SIGTERM', () => shutdown(0));
  process.on('exit', () => {
    backend.close();
    killChild(webChild);
  });

  console.log('[dev-all] 后端 http://localhost:5555 ，前端 http://localhost:5556');
  backend.start();

  const spec = spawnSpec(NPM, ['--prefix', 'web', 'run', 'dev']);
  webChild = spawn(spec.file, spec.args, {
    cwd: ROOT,
    env: process.env,
    stdio: 'inherit',
    shell: spec.shell,
  });
  webChild.on('error', (err) => {
    console.error(`[dev-all] 无法启动前端：${err.message}`);
    shutdown(1);
  });
  webChild.on('exit', (code) => {
    if (!shuttingDown) {
      console.error(`[dev-all] 前端已退出（退出码 ${code ?? 0}），正在停止后端`);
      shutdown(code ?? 0);
    }
  });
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

function e2e() {
  run(process.execPath, ['e2e/run.mjs', ...process.argv.slice(3)], { cwd: ROOT });
}

function e2eSsh() {
  run(process.execPath, ['e2e/ssh-server.mjs', ...process.argv.slice(3)], { cwd: ROOT });
}

function seedDemo() {
  mkdirSync(join(BACKEND, 'bin'), { recursive: true });
  run(
    'go',
    ['build', '-trimpath', '-ldflags', '-s -w', '-o', join('bin', `haven${EXE}`), './cmd/haven'],
    { cwd: BACKEND, env: goEnv() },
  );
  const bin = join(BACKEND, 'bin', `haven${EXE}`);
  run(bin, ['seed-demo', ...process.argv.slice(3)], {
    cwd: ROOT,
    env: { HAVEN_DATA_DIR: process.env.HAVEN_DATA_DIR || join(ROOT, 'app_data') },
  });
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
  e2e,
  'e2e-ssh': e2eSsh,
  'seed-demo': seedDemo,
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
