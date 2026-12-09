import { lstat, mkdir, open, readlink, realpath, stat } from 'node:fs/promises';
import { dirname, isAbsolute, join, relative, sep } from 'node:path';

import { env } from '../../config/env.js';
import { getConfig } from '../../config/index.js';
import { CONFIG_DIR_NAME, TRASH_DIR_NAME, memberFilesRoot } from '../../config/paths.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { isSuperadmin } from '../user/roles.js';

/**
 * 文件模块的路径安全约定：
 * - 超级管理员根目录 = 挂载目录（<dataDir>），管理员和普通用户 = <dataDir>/.h_config/userFiles/<userId>
 * - `.h_config` 只对超级管理员开放（通过「配置」入口）
 * - API 里的路径永远是 POSIX 风格、以 / 开头（根目录就是 /）
 * - 只接受相对根目录的路径，拒绝绝对路径、反斜杠、..、NUL、控制字符
 * - 逐段 lstat，任何符号链接都拒绝（避免跳出用户目录）
 * - 文件名按跨平台安全集合校验（Windows 保留名、非法字符、结尾点/空格）
 */

export function textMaxBytes(): number {
  return getConfig().limits.files.textFileMb * 1024 * 1024;
}

const INVALID_NAME_CHARS = /[\\/:*?"<>|\u0000-\u001f]/;
const WINDOWS_RESERVED = /^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$/i;

export function isReservedName(name: string): boolean {
  const lower = name.toLowerCase();
  return lower === CONFIG_DIR_NAME || lower === TRASH_DIR_NAME;
}

export function assertValidName(name: string): void {
  if (!name || name === '.' || name === '..') {
    throw AppError.badRequest('文件名不合法');
  }
  if (name.length > 255) throw AppError.badRequest('文件名过长');
  if (INVALID_NAME_CHARS.test(name)) throw AppError.badRequest('文件名包含非法字符');
  if (WINDOWS_RESERVED.test(name)) throw AppError.badRequest('文件名是系统保留名');
  if (/[. ]$/.test(name)) throw AppError.badRequest('文件名不能以点或空格结尾');
}

/**
 * 读取已有文件时的宽松校验。
 *
 * 文件可能是其它应用创建的，Linux/macOS 上 `:`、`?`、`*`、`|`、反斜杠等
 * 都是合法文件名，不能因为写入时的跨平台限制就拒绝读取。
 * 这里只保留结构安全：空名、`.`、`..`、`/`、NUL；Windows 上再加系统限制。
 */
export function assertReadableName(
  name: string,
  platform: NodeJS.Platform = process.platform,
): void {
  if (!name || name === '.' || name === '..') {
    throw AppError.badRequest('文件名不合法');
  }
  if (name.length > 255) throw AppError.badRequest('文件名过长');

  if (platform === 'win32') {
    if (INVALID_NAME_CHARS.test(name)) throw AppError.badRequest('文件名包含非法字符');
    if (WINDOWS_RESERVED.test(name)) throw AppError.badRequest('文件名是系统保留名');
    if (/[. ]$/.test(name)) throw AppError.badRequest('文件名不能以点或空格结尾');
    return;
  }

  // POSIX 只禁止路径分隔符和 NUL，其余字符交给文件系统
  if (name.includes('/') || name.includes('\0')) {
    throw AppError.badRequest('文件名包含非法字符');
  }
}

/** 把任意输入规范成 /a/b 形式；写入接口使用，名字必须是跨平台安全名 */
export function normalizeRel(input: string | undefined | null): string {
  const raw = (input ?? '').toString();

  if (raw.length > 1024) throw AppError.badRequest('路径过长');
  if (raw.includes('\0')) throw AppError.badRequest('路径不合法');
  if (raw.includes('\\')) throw AppError.badRequest('路径不能包含反斜杠');

  const segments = raw.split('/').filter((segment) => segment.length > 0);
  for (const segment of segments) {
    if (segment === '.' || segment === '..') throw AppError.badRequest('路径不合法');
    assertValidName(segment);
  }

  // .h_trash 仍然禁止直接访问；.h_config 允许管理员通过“配置”入口浏览
  if (segments[0] && segments[0].toLowerCase() === TRASH_DIR_NAME) {
    throw AppError.badRequest('回收站请通过回收站页面访问');
  }

  return `/${segments.join('/')}`;
}

/** 读取已有路径时使用：允许其它系统/应用创建的合法文件名 */
export function normalizeRelRead(
  input: string | undefined | null,
  platform: NodeJS.Platform = process.platform,
): string {
  const raw = (input ?? '').toString();

  if (raw.length > 1024) throw AppError.badRequest('路径过长');
  if (raw.includes('\0')) throw AppError.badRequest('路径不合法');
  // Windows 的反斜杠是路径分隔符，读取路径也不能放进来；POSIX 下它是普通字符
  if (platform === 'win32' && raw.includes('\\')) {
    throw AppError.badRequest('路径不能包含反斜杠');
  }

  const segments = raw.split('/').filter((segment) => segment.length > 0);
  for (const segment of segments) {
    if (segment === '.' || segment === '..') throw AppError.badRequest('路径不合法');
    assertReadableName(segment, platform);
  }

  if (segments[0] && segments[0].toLowerCase() === TRASH_DIR_NAME) {
    throw AppError.badRequest('回收站请通过回收站页面访问');
  }

  return `/${segments.join('/')}`;
}

export function joinRel(parentRel: string, name: string): string {
  assertValidName(name);
  const parent = normalizeRelRead(parentRel);
  return normalizeRelRead(parent === '/' ? `/${name}` : `${parent}/${name}`);
}

/** 移动/复制已有条目时使用：名字来自磁盘上已存在的条目，允许特殊字符 */
export function joinRelRead(parentRel: string, name: string): string {
  assertReadableName(name);
  const parent = normalizeRelRead(parentRel);
  return normalizeRelRead(parent === '/' ? `/${name}` : `${parent}/${name}`);
}

/** 根目录仍然不允许新建 .h_config / .h_trash；已存在的 .h_config 可以正常浏览 */
export function assertCanCreateAt(parentRel: string, name: string): void {
  const parent = normalizeRelRead(parentRel);
  if (parent === '/' && isReservedName(name)) {
    throw AppError.badRequest('根目录下不能创建系统保留名称');
  }
}

export function parentRel(rel: string): string {
  const normalized = normalizeRelRead(rel);
  if (normalized === '/') return '/';
  const index = normalized.lastIndexOf('/');
  return index <= 0 ? '/' : normalized.slice(0, index);
}

export function baseName(rel: string): string {
  const normalized = normalizeRelRead(rel);
  return normalized === '/' ? '' : normalized.slice(normalized.lastIndexOf('/') + 1);
}

export function userRoot(userId: string): string {
  // userId 是 ULID，只允许安全字符，避免拼出目录穿越
  if (!/^[0-9A-Za-z_-]{16,64}$/.test(userId)) {
    throw AppError.forbidden('用户标识不合法');
  }

  // 只有超级管理员可以浏览挂载目录；管理员和普通用户都隔离在 .h_config/userFiles 下
  const user = userRepo.findById(userId);
  return isSuperadmin(user) ? env.dataDir : memberFilesRoot(userId);
}

export async function ensureUserRoot(userId: string): Promise<string> {
  const root = userRoot(userId);
  await mkdir(root, { recursive: true });
  return root;
}

export function trashRoot(userId: string): string {
  return join(userRoot(userId), TRASH_DIR_NAME);
}

export async function ensureTrashRoot(userId: string): Promise<string> {
  const root = trashRoot(userId);
  await mkdir(root, { recursive: true });
  return root;
}

interface WalkOptions {
  /** 最后一段是否必须存在（读取/删除 true，新建 false） */
  finalMustExist: boolean;
  /** 最后一段存在时是否必须是目录 */
  finalMustBeDir?: boolean;
  /** 列表等场景允许返回指向外部/失效的符号链接（只展示，不允许读取） */
  allowExternalFinal?: boolean;
}

export interface ResolvedPath {
  root: string;
  /** 用户根目录的真实路径（realpath），用于越界判断 */
  rootReal: string;
  /** 逻辑绝对路径（不解析符号链接），删除/改名操作作用于链接本身 */
  abs: string;
  /** 真实目标路径，读取/下载/写入使用；新建目标时为父目录真实路径 + 名称 */
  real: string;
  rel: string;
  /** 最后一段的 lstat（符号链接返回链接本身的信息） */
  stat?: Awaited<ReturnType<typeof lstat>>;
  /** 跟随符号链接后的 stat（失效链接为 undefined） */
  targetStat?: Awaited<ReturnType<typeof stat>>;
  /** 符号链接的原始指向 */
  linkTarget?: string;
  /** 目标在用户根目录之外或链接已失效 */
  external: boolean;
}

/** target 是否位于 base 之内（含相等），跨盘符/../ 都视为越界 */
export function isWithinRoot(base: string, target: string): boolean {
  const rel = relative(base, target);
  if (rel === '') return true;
  return rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel);
}

/** 配置目录是否允许在文件管理器里访问（默认关闭，由超级管理员在设置中开启） */
export function isConfigDirAccessAllowed(): boolean {
  return getConfig().files.allowConfigDir;
}

function configDirDisabledError(): AppError {
  return new AppError(
    'CONFIG_DIR_DISABLED',
    '配置目录访问已关闭',
    403,
    '请到「设置 → 系统配置」中开启“允许访问配置目录”',
  );
}

function assertConfigDirAccess(normalized: string): void {
  if (isConfigDirAccessAllowed()) return;
  const first = normalized.split('/').filter(Boolean)[0];
  if (first !== CONFIG_DIR_NAME) return;
  throw configDirDisabledError();
}

/** 防止通过符号链接绕过逻辑路径检查，实际落到 .h_config */
function isConfigRealAccessBlocked(rootReal: string, realPath: string): boolean {
  if (isConfigDirAccessAllowed()) return false;
  const first = relative(rootReal, realPath).split(sep).filter(Boolean)[0];
  return first?.toLowerCase() === CONFIG_DIR_NAME;
}

/**
 * 逐段解析路径，最终用 realpath 校验是否仍在用户根目录内。
 *
 * - 中间段允许是符号链接，但真实路径必须仍在根目录内
 * - 最后一段允许符号链接：指向根目录内则视为目标文件/目录；指向外部或失效则标记 external
 * - 新建目标（最后一段不存在）校验父目录真实路径仍在根目录内
 */
async function walk(userId: string, rel: string, options: WalkOptions): Promise<ResolvedPath> {
  const root = await ensureUserRoot(userId);
  const rootReal = (await realpath(root).catch(() => null)) ?? root;
  const normalized = normalizeRelRead(rel);
  assertConfigDirAccess(normalized);
  const segments = normalized.split('/').filter(Boolean);

  let current = root;
  let finalStat: Awaited<ReturnType<typeof lstat>> | undefined;
  let linkTarget: string | undefined;
  let real = rootReal;
  let external = false;

  for (let index = 0; index < segments.length; index += 1) {
    const segment = segments[index] as string;
    current = join(current, segment);
    const isFinal = index === segments.length - 1;

    const info = await lstat(current).catch(() => null);
    if (!info) {
      if (isFinal && !options.finalMustExist) {
        const parentReal = await realpath(dirname(current)).catch(() => null);
        if (!parentReal || !isWithinRoot(rootReal, parentReal)) {
          throw AppError.forbidden('路径超出可访问目录');
        }
        if (isConfigRealAccessBlocked(rootReal, parentReal)) throw configDirDisabledError();
        real = join(parentReal, segment);
        finalStat = undefined;
        break;
      }
      throw AppError.notFound('文件或目录不存在');
    }

    const resolvedReal = await realpath(current).catch(() => null);

    if (isFinal) {
      finalStat = info;
      if (info.isSymbolicLink()) {
        linkTarget = await readlink(current).catch(() => '');
      }

      if (resolvedReal) {
        const configBlocked = isConfigRealAccessBlocked(rootReal, resolvedReal);
        if (!isWithinRoot(rootReal, resolvedReal) || configBlocked) {
          if (!options.allowExternalFinal) {
            if (configBlocked) throw configDirDisabledError();
            throw AppError.forbidden('符号链接指向可访问目录之外');
          }
          external = true;
          real = current;
        } else {
          real = resolvedReal;
        }
      } else {
        // 失效链接：读取时拒绝，列表时允许展示
        external = info.isSymbolicLink();
        real = current;
      }
    } else {
      if (!resolvedReal || !isWithinRoot(rootReal, resolvedReal)) {
        throw AppError.forbidden('符号链接指向可访问目录之外');
      }
      if (isConfigRealAccessBlocked(rootReal, resolvedReal)) throw configDirDisabledError();

      const target = await stat(current).catch(() => null);
      if (!target || !target.isDirectory()) {
        throw AppError.badRequest('路径中包含非目录');
      }
    }
  }

  if (segments.length === 0) {
    finalStat = await lstat(root);
    real = rootReal;
  }

  const targetStat =
    finalStat && !external ? await stat(current).catch(() => undefined) : undefined;

  if (finalStat?.isSymbolicLink() && !targetStat) {
    external = true;
    if (!options.allowExternalFinal) {
      throw AppError.forbidden('符号链接已失效或指向可访问目录之外');
    }
  }

  if (options.finalMustBeDir && finalStat && !targetStat?.isDirectory()) {
    throw AppError.badRequest('目标不是目录');
  }

  return {
    root,
    rootReal,
    abs: current,
    real,
    rel: normalized,
    ...(finalStat ? { stat: finalStat } : {}),
    ...(targetStat ? { targetStat } : {}),
    ...(linkTarget ? { linkTarget } : {}),
    external,
  };
}

export async function resolveExisting(userId: string, rel: string) {
  return walk(userId, rel, { finalMustExist: true });
}

export async function resolveExistingDir(userId: string, rel: string) {
  return walk(userId, rel, { finalMustExist: true, finalMustBeDir: true });
}

/** 新建目标：父目录必须存在，最后一段允许不存在；已存在的外部链接交给调用方按同名处理 */
export async function resolveNewTarget(userId: string, rel: string) {
  const normalized = normalizeRelRead(rel);
  const name = normalized === '/' ? '' : normalized.slice(normalized.lastIndexOf('/') + 1);
  // 新建/重命名/上传的最后一段仍然必须符合写入规则
  if (name) assertValidName(name);
  return walk(userId, normalized, { finalMustExist: false, allowExternalFinal: true });
}

/**
 * 移动、复制、从回收站恢复已有条目时使用。
 * 最后一段来自磁盘上已存在的条目，允许特殊字符，只做结构校验。
 */
export async function resolveNewTargetRead(userId: string, rel: string) {
  return walk(userId, rel, { finalMustExist: false, allowExternalFinal: true });
}

/** 列表/树/搜索展示：允许返回指向外部或已失效的符号链接 */
export async function describeEntry(userId: string, rel: string) {
  return walk(userId, rel, { finalMustExist: true, allowExternalFinal: true });
}

/**
 * 列出目录时解析单个直接子项。
 *
 * 父目录已经走过完整的 realpath 校验，普通子项不可能越界：
 * 父目录真实路径 + 文件名就是子项真实路径，只做一次 lstat 即可，
 * 不需要像 walk 那样再 realpath 一遍。
 *
 * 只有符号链接（Windows junction 也算）才走完整校验，
 * 保留「指向根目录外 / 已失效」的 external 判定。
 */
export async function describeChild(
  userId: string,
  parent: ResolvedPath,
  name: string,
): Promise<ResolvedPath | null> {
  const abs = join(parent.abs, name);
  const info = await lstat(abs).catch(() => null);
  if (!info) return null;

  const rel = joinRelRead(parent.rel, name);

  if (!info.isSymbolicLink()) {
    return {
      root: parent.root,
      rootReal: parent.rootReal,
      abs,
      real: join(parent.real, name),
      rel,
      stat: info,
      targetStat: info,
      external: false,
    };
  }

  return walk(userId, rel, { finalMustExist: true, allowExternalFinal: true });
}

const MIME_MAP: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  avif: 'image/avif',
  bmp: 'image/bmp',
  ico: 'image/x-icon',
  svg: 'image/svg+xml',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  ogg: 'audio/ogg',
  flac: 'audio/flac',
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  mp4: 'video/mp4',
  webm: 'video/webm',
  mkv: 'video/x-matroska',
  mov: 'video/quicktime',
  pdf: 'application/pdf',
  zip: 'application/zip',
  rar: 'application/vnd.rar',
  '7z': 'application/x-7z-compressed',
  tar: 'application/x-tar',
  gz: 'application/gzip',
  json: 'application/json',
  xml: 'application/xml',
  txt: 'text/plain',
  md: 'text/markdown',
  css: 'text/css',
  html: 'text/html',
  js: 'text/javascript',
  mjs: 'text/javascript',
  cjs: 'text/javascript',
  map: 'application/json',
  wasm: 'application/wasm',
  webmanifest: 'application/manifest+json',
  ts: 'text/typescript',
  vue: 'text/plain',
  yml: 'text/yaml',
  yaml: 'text/yaml',
  csv: 'text/csv',
  log: 'text/plain',
  sh: 'text/x-shellscript',
  py: 'text/x-python',
  go: 'text/x-go',
  rs: 'text/x-rust',
  java: 'text/x-java',
  c: 'text/x-c',
  cpp: 'text/x-c++',
  h: 'text/x-c',
  sql: 'text/x-sql',
};

export function extensionOf(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot <= 0 ? '' : name.slice(dot + 1).toLowerCase();
}

export function mimeOf(name: string): string {
  return MIME_MAP[extensionOf(name)] ?? 'application/octet-stream';
}

const TEXT_EXTENSIONS = new Set([
  'txt',
  'md',
  'markdown',
  'json',
  'jsonc',
  'xml',
  'yml',
  'yaml',
  'toml',
  'ini',
  'conf',
  'env',
  'css',
  'scss',
  'less',
  'html',
  'htm',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'ts',
  'tsx',
  'vue',
  'svelte',
  'log',
  'csv',
  'tsv',
  'sh',
  'bash',
  'zsh',
  'ps1',
  'py',
  'go',
  'rs',
  'java',
  'kt',
  'c',
  'h',
  'cpp',
  'hpp',
  'cs',
  'php',
  'rb',
  'lua',
  'sql',
  'dockerfile',
  'makefile',
  'gitignore',
  'editorconfig',
]);

const TEXT_FILENAMES = new Set([
  'dockerfile',
  'makefile',
  'license',
  'readme',
  'changelog',
  '.env',
  '.gitignore',
  '.editorconfig',
  '.npmrc',
  '.prettierrc',
  '.eslintrc',
]);

export function isTextName(name: string): boolean {
  const lower = name.toLowerCase();
  if (TEXT_FILENAMES.has(lower)) return true;
  return TEXT_EXTENSIONS.has(extensionOf(lower));
}

/**
 * 按内容判断是否文本文件，而不是只看后缀。
 * 规则：不超过 2MB、前 4KB 没有 NUL、能按 UTF-8 解码、控制字符比例很低。
 * 这样没有后缀的 README、配置、日志也能直接编辑；伪装的二进制文件则拒绝。
 */
export async function isProbablyTextFile(
  abs: string,
  size: number,
  _name: string,
): Promise<boolean> {
  if (size === 0) return true;
  if (size > textMaxBytes()) return false;

  let handle: Awaited<ReturnType<typeof open>> | null = null;
  try {
    handle = await open(abs, 'r');
    const buffer = Buffer.alloc(Math.min(4096, size));
    const { bytesRead } = await handle.read(buffer, 0, buffer.length, 0);
    const sample = buffer.subarray(0, bytesRead);
    if (sample.includes(0)) return false;

    let text = '';
    for (let trim = 0; trim <= 3; trim += 1) {
      try {
        text = new TextDecoder('utf-8', { fatal: true }).decode(
          trim === 0 ? sample : sample.subarray(0, Math.max(0, sample.length - trim)),
        );
        break;
      } catch {
        // 采样可能截断多字节字符，去掉尾部 1-3 字节再试
      }
    }
    if (!text) return false;

    let control = 0;
    for (const char of text) {
      const code = char.codePointAt(0) ?? 0;
      if (code === 9 || code === 10 || code === 13) continue;
      if (code < 32 || code === 0x7f) control += 1;
    }
    return control / Math.max(1, text.length) < 0.02;
  } catch {
    return false;
  } finally {
    await handle?.close().catch(() => undefined);
  }
}

export function isHiddenName(name: string): boolean {
  return name.startsWith('.');
}
