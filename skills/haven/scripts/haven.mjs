#!/usr/bin/env node

import { existsSync, readFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const SKILL_DIR = resolve(SCRIPT_DIR, '..');

function parseEnvFile(file) {
  const text = readFileSync(file, 'utf8');
  for (const rawLine of text.split(/\r?\n/)) {
    let line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    if (line.startsWith('export ')) line = line.slice(7).trim();
    const eq = line.indexOf('=');
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    if (!key.startsWith('HAVEN_')) continue;
    let value = line.slice(eq + 1).trim();
    if (
      (value.startsWith('"') && value.endsWith('"') && value.length >= 2) ||
      (value.startsWith("'") && value.endsWith("'") && value.length >= 2)
    ) {
      value = value.slice(1, -1);
    } else {
      const comment = value.search(/\s+#/);
      if (comment >= 0) value = value.slice(0, comment).trim();
    }
    if (process.env[key] === undefined || process.env[key] === '') {
      process.env[key] = value;
    }
  }
}

function loadEnvFile() {
  const candidates = [];
  if (process.env.HAVEN_ENV_FILE) candidates.push(resolve(process.env.HAVEN_ENV_FILE));
  candidates.push(join(SKILL_DIR, '.env'));
  candidates.push(join(process.cwd(), '.env'));
  candidates.push(join(homedir(), '.haven.env'));
  for (const file of candidates) {
    if (file && existsSync(file)) {
      parseEnvFile(file);
      return file;
    }
  }
  return null;
}

loadEnvFile();

const BASE_URL = (process.env.HAVEN_BASE_URL || 'http://127.0.0.1:5555').replace(/\/+$/, '');
const TOKEN = (process.env.HAVEN_TOKEN || '').trim();

function fail(message, code = 1) {
  console.error(message);
  process.exit(code);
}

if (!TOKEN) {
  fail(
    '缺少 HAVEN_TOKEN。请在 `skills/haven/.env`（可从 `.env.example` 复制）或进程环境变量中设置；' +
      'Token 可在 Haven「设置 → 安全 → 访问 Token」创建。',
  );
}

const args = process.argv.slice(2);

function parseArgs(list) {
  const positional = [];
  const flags = {};
  for (let i = 0; i < list.length; i += 1) {
    const item = list[i];
    if (item.startsWith('--')) {
      const key = item.slice(2);
      const next = list[i + 1];
      if (next === undefined || next.startsWith('--')) {
        flags[key] = true;
      } else {
        flags[key] = next;
        i += 1;
      }
    } else {
      positional.push(item);
    }
  }
  return { positional, flags };
}

function requireFlag(flags, name) {
  const value = flags[name];
  if (typeof value !== 'string' || !value.trim()) {
    fail(`缺少参数 --${name}`);
  }
  return value.trim();
}

function listFlag(value) {
  if (typeof value !== 'string') return undefined;
  const items = value
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean);
  return items.length ? items : undefined;
}

function numberFlag(value, name) {
  if (value === undefined) return undefined;
  const n = Math.floor(Number(value));
  if (!Number.isFinite(n) || n <= 0) fail(`参数 --${name} 必须是正整数`);
  return n;
}

function parseDue(value) {
  if (typeof value !== 'string' || !value.trim()) return undefined;
  const raw = value.trim();
  if (/^\d{10,}$/.test(raw)) return Number(raw);
  const ms = Date.parse(raw);
  if (Number.isNaN(ms)) fail(`无法解析时间：${raw}（请使用 ISO 时间或 Unix 毫秒时间戳）`);
  return ms;
}

async function request(method, path, { query, body } = {}) {
  const url = new URL(`${BASE_URL}${path}`);
  if (query) {
    for (const [key, value] of Object.entries(query)) {
      if (value === undefined || value === null || value === '') continue;
      url.searchParams.set(key, String(value));
    }
  }
  const headers = { Authorization: `Bearer ${TOKEN}`, Accept: 'application/json' };
  const init = { method, headers };
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(url, init);
  } catch (error) {
    fail(`无法连接 Haven（${BASE_URL}）：${error.message}`);
  }
  const text = await res.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  if (!res.ok) {
    const detail =
      data && typeof data === 'object'
        ? `${data.code || res.status}：${data.detail || data.title || '请求失败'}`
        : `HTTP ${res.status}`;
    if (res.status === 401) {
      fail(`访问 Token 无效或已过期（${detail}）。请在 Haven「设置 → 安全 → 访问 Token」重新创建。`);
    }
    fail(detail);
  }
  return data;
}

function output(data) {
  process.stdout.write(`${JSON.stringify(data, null, 2)}\n`);
}

function pickFolderValue(flags, idKeys = []) {
  for (const key of [...idKeys, 'folder']) {
    if (typeof flags[key] === 'string' && flags[key].trim()) return flags[key].trim();
  }
  return undefined;
}

async function resolveNotebookId(value, flagName = 'folder') {
  if (!value) return undefined;
  const data = await request('GET', '/api/notebooks');
  const list = Array.isArray(data) ? data : Array.isArray(data?.items) ? data.items : [];
  const byId = list.find((item) => item && item.id === value);
  if (byId) return byId.id;
  const byName = list.filter((item) => item && item.name === value);
  if (byName.length === 1) return byName[0].id;
  if (byName.length > 1) {
    fail(`找到多个同名笔记文件夹「${value}」，请改用文件夹 ID 指定 --${flagName}`);
  }
  fail(
    `未找到笔记文件夹「${value}」。可用文件夹：` +
      (list.length ? list.map((item) => `${item.name}（${item.id}）`).join('、') : '暂无，请先在 Haven 中创建笔记文件夹'),
  );
}

async function resolveBookmarkGroupId(value, flagName = 'group') {
  if (!value) return undefined;
  const data = await request('GET', '/api/bookmarks/tree');
  const list = Array.isArray(data?.groups) ? data.groups : [];
  const byId = list.find((item) => item && item.id === value);
  if (byId) return byId.id;
  const byName = list.filter((item) => item && item.name === value);
  if (byName.length === 1) return byName[0].id;
  if (byName.length > 1) {
    fail(`找到多个同名书签文件夹「${value}」，请改用文件夹 ID 指定 --${flagName}`);
  }
  fail(
    `未找到书签文件夹「${value}」。可用文件夹：` +
      (list.length ? list.map((item) => `${item.name}（${item.id}）`).join('、') : '暂无，请先在 Haven 中创建书签分组'),
  );
}

const { positional, flags } = parseArgs(args);
const [area, action, ...rest] = positional;

async function main() {
  if (!area) {
    fail(
      '用法：haven.mjs <notes|bookmarks|todos|me> ...\n' +
        '  notes search <关键词> [--limit N]\n' +
        '  notes get <ID>\n' +
        '  notes folders [create --name 文件夹名]\n' +
        '  notes create --title T [--content C] [--tags a,b] [--folder 文件夹名或ID]\n' +
        '  bookmarks search <关键词> [--limit N]\n' +
        '  bookmarks groups [create --name 分组名]\n' +
        '  bookmarks list [--group ID]\n' +
        '  bookmarks create --url URL [--title T] [--description D] [--tags a,b] [--folder 分组名或ID]\n' +
        '  todos list [--scope pending|done] [--limit N]\n' +
        '  todos summary\n' +
        '  todos create --title T [--note N] [--due ISO|ms]',
    );
  }

  if (area === 'me') {
    return output(await request('GET', '/api/users/me'));
  }

  if (area === 'notes') {
    if (action === 'search') {
      const q = rest[0];
      if (!q) fail('用法：notes search <关键词>');
      return output(
        await request('GET', '/api/notes', {
          query: { q, limit: numberFlag(flags.limit, 'limit') ?? 20 },
        }),
      );
    }
    if (action === 'get') {
      if (!rest[0]) fail('用法：notes get <笔记ID>');
      return output(await request('GET', `/api/notes/${encodeURIComponent(rest[0])}`));
    }
    if (action === 'folders') {
      if (rest[0] === 'create') {
        const name = requireFlag(flags, 'name');
        return output(await request('POST', '/api/notebooks', { body: { name } }));
      }
      return output(await request('GET', '/api/notebooks'));
    }
    if (action === 'create') {
      const body = {
        title: requireFlag(flags, 'title'),
        content: typeof flags.content === 'string' ? flags.content : '',
      };
      const tags = listFlag(flags.tags);
      if (tags) body.tags = tags;
      const notebookValue = pickFolderValue(flags, ['notebook']);
      const notebookId = await resolveNotebookId(notebookValue, 'notebook');
      if (notebookId) body.notebookId = notebookId;
      return output(await request('POST', '/api/notes', { body }));
    }
  }

  if (area === 'bookmarks') {
    if (action === 'search') {
      const q = rest[0];
      if (!q) fail('用法：bookmarks search <关键词>');
      return output(
        await request('GET', '/api/bookmarks/search', {
          query: { q, limit: numberFlag(flags.limit, 'limit') ?? 20 },
        }),
      );
    }
    if (action === 'groups') {
      if (rest[0] === 'create') {
        const name = requireFlag(flags, 'name');
        const body = { name };
        if (typeof flags.parent === 'string' && flags.parent.trim()) body.parentId = flags.parent.trim();
        return output(await request('POST', '/api/bookmark-groups', { body }));
      }
      return output(await request('GET', '/api/bookmarks/tree'));
    }
    if (action === 'list') {
      const groupId = typeof flags.group === 'string' ? flags.group : undefined;
      return output(
        await request('GET', '/api/bookmarks/list', {
          query: {
            scope: groupId ? 'group' : 'all',
            groupId,
            page: numberFlag(flags.page, 'page') ?? 1,
            pageSize: numberFlag(flags.limit, 'limit') ?? 50,
          },
        }),
      );
    }
    if (action === 'create') {
      const body = { url: requireFlag(flags, 'url') };
      if (typeof flags.title === 'string') body.title = flags.title;
      if (typeof flags.description === 'string') body.description = flags.description;
      const tags = listFlag(flags.tags);
      if (tags) body.tags = tags;
      const groupValue = pickFolderValue(flags, ['group']);
      const groupId = await resolveBookmarkGroupId(groupValue, 'group');
      if (groupId) body.groupId = groupId;
      return output(await request('POST', '/api/bookmarks', { body }));
    }
  }

  if (area === 'todos') {
    if (action === 'list') {
      const scope = typeof flags.scope === 'string' ? flags.scope : 'pending';
      return output(
        await request('GET', '/api/reminders', {
          query: { scope, limit: numberFlag(flags.limit, 'limit') ?? 20 },
        }),
      );
    }
    if (action === 'summary') {
      return output(await request('GET', '/api/reminders/summary'));
    }
    if (action === 'create') {
      const body = { title: requireFlag(flags, 'title') };
      if (typeof flags.note === 'string') body.note = flags.note;
      const dueAt = parseDue(flags.due);
      if (dueAt !== undefined) body.dueAt = dueAt;
      return output(await request('POST', '/api/reminders', { body }));
    }
  }

  fail(`未知命令：${[area, action].filter(Boolean).join(' ')}`);
}

await main();
