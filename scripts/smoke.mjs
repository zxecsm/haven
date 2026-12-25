#!/usr/bin/env node
// Haven Go 后端可执行冒烟脚本（Node 24+，使用内置 fetch）。
// 用法：node scripts/smoke.mjs
// 环境变量：BASE_URL（默认 http://127.0.0.1:5555）、ADMIN_USER（admin）、ADMIN_PASSWORD

const BASE = (process.env.BASE_URL || 'http://127.0.0.1:5555').replace(/\/$/, '');
const ADMIN_USER = process.env.ADMIN_USER || 'admin';
const ADMIN_PASSWORD = process.env.ADMIN_PASSWORD || 'admin-pass-123';

function assert(cond, message) {
  if (!cond) throw new Error(`断言失败：${message}`);
}

function parseCookies(res, jar) {
  const list = typeof res.headers.getSetCookie === 'function' ? res.headers.getSetCookie() : [];
  for (const raw of list) {
    const first = raw.split(';')[0];
    const idx = first.indexOf('=');
    if (idx <= 0) continue;
    const name = first.slice(0, idx);
    const value = first.slice(idx + 1);
    if (value === '' || /Max-Age=0/i.test(raw)) jar.delete(name);
    else jar.set(name, value);
  }
}

function createClient() {
  const jar = new Map();
  async function request(method, path, { body, headers = {}, form, raw, redirect = 'manual' } = {}) {
    const h = { ...headers };
    if (jar.size > 0) h.Cookie = [...jar.entries()].map(([k, v]) => `${k}=${v}`).join('; ');
    let payload;
    if (form) {
      payload = form;
    } else if (raw !== undefined) {
      payload = raw;
    } else if (body !== undefined) {
      h['Content-Type'] = 'application/json';
      payload = JSON.stringify(body);
    }
    const res = await fetch(`${BASE}${path}`, { method, headers: h, body: payload, redirect });
    parseCookies(res, jar);
    const ct = res.headers.get('content-type') || '';
    const text = await res.text();
    let data = text;
    if (ct.includes('json') && text) {
      try {
        data = JSON.parse(text);
      } catch {
        // keep text
      }
    }
    return { status: res.status, headers: res.headers, data, text };
  }
  return { request, jar, get: (p, o) => request('GET', p, o), post: (p, b, o = {}) => request('POST', p, { ...o, body: b }), put: (p, b, o = {}) => request('PUT', p, { ...o, body: b }), patch: (p, b, o = {}) => request('PATCH', p, { ...o, body: b }), del: (p, o) => request('DELETE', p, o) };
}

const PNG_1X1 = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);

const steps = [];
function step(name) {
  steps.push(name);
  console.log(`[smoke] ${name}`);
}

async function main() {
  const anon = createClient();

  step('health');
  const health = await anon.get('/api/health');
  assert(health.status === 200 && health.data?.status === 'ok', `health=${health.status} ${health.text}`);

  step('login');
  const admin = createClient();
  const login = await admin.post('/api/auth/login', { username: ADMIN_USER, password: ADMIN_PASSWORD });
  assert(login.status === 200 && login.data?.user?.id, `login=${login.status} ${login.text}`);
  assert(admin.jar.has('sid'), 'login missing sid cookie');

  step('me + limits');
  const me = await admin.get('/api/users/me');
  assert(me.status === 200 && me.data?.id === login.data.user.id, `me=${me.status}`);
  const limits = await admin.get('/api/users/limits');
  assert(limits.status === 200 && typeof limits.data?.bulk === 'number', 'limits');

  step('notes CRUD + FTS search');
  const note = await admin.post('/api/notes', { title: '冒烟测试笔记', content: 'alpha smoke beta 搜索词', tags: ['smoke'] });
  assert(note.status === 201 && note.data?.id?.length === 26, `create note=${note.status} ${note.text}`);
  const search = await admin.get('/api/notes?q=smoke');
  assert(search.status === 200 && search.data?.items?.some((i) => i.id === note.data.id), `search=${search.status} ${search.text}`);

  step('files dir + text + Range');
  const folder = await admin.post('/api/files/dir', { path: '/', name: `smoke-${Date.now()}` });
  assert(folder.status === 201 || folder.status === 200, `mkdir=${folder.status} ${folder.text}`);
  const folderPath = `/${folder.data?.name || ''}`;
  const fileName = `note-${Date.now()}.txt`;
  const created = await admin.post('/api/files/file', { path: folderPath, name: fileName, content: 'hello smoke file' });
  assert(created.status === 201 || created.status === 200, `file create=${created.status} ${created.text}`);
  const filePath = encodeURIComponent(`${folderPath}/${fileName}`);
  const raw = await admin.get(`/api/files/raw?path=${filePath}`, { headers: { Range: 'bytes=0-4' } });
  assert(raw.status === 206 && raw.text === 'hello', `range=${raw.status} ${raw.text}`);

  step('image upload + public /i/:id + trash');
  const form = new FormData();
  form.append('file', new Blob([PNG_1X1], { type: 'image/png' }), 'smoke.png');
  form.append('title', '冒烟图');
  const uploaded = await admin.request('POST', '/api/images/upload', { form });
  assert(uploaded.status === 201 && uploaded.data?.id, `image upload=${uploaded.status} ${uploaded.text}`);
  const imageId = uploaded.data.id;
  const pubImg = await anon.get(`/i/${imageId}`);
  assert(pubImg.status === 200 && pubImg.headers.get('content-type')?.startsWith('image/'), `public image=${pubImg.status}`);
  const delImg = await admin.del(`/api/images/${imageId}`);
  assert(delImg.status === 204, `delete image=${delImg.status}`);

  step('chat self conversation + message + history');
  const convs = await admin.get('/api/chat/conversations?pageSize=50');
  assert(convs.status === 200 && Array.isArray(convs.data?.items), `chat list=${convs.status}`);
  const selfConv = convs.data.items.find((c) => c.self);
  assert(selfConv, 'self conversation not found');
  const sent = await admin.post(`/api/chat/conversations/${selfConv.id}/messages`, { type: 'text', text: 'smoke message' });
  assert(sent.status === 201 && sent.data?.id, `send message=${sent.status} ${sent.text}`);
  const msgs = await admin.get(`/api/chat/conversations/${selfConv.id}/messages?limit=10`);
  assert(msgs.status === 200 && msgs.data?.items?.some((m) => m.content === 'smoke message'), 'message history');

  step('notifications + external receive');
  const rotate = await admin.post('/api/notifications/settings/receive/rotate', {});
  assert(rotate.status === 200 && rotate.data?.token, `rotate receive=${rotate.status} ${rotate.text}`);
  const saveSettings = await admin.put('/api/notifications/settings', { receive: { enabled: true } });
  assert(saveSettings.status === 200, `notify settings=${saveSettings.status} ${saveSettings.text}`);
  const receive = await anon.request('POST', `/api/s/${rotate.data.token}`, { body: { text: '来自冒烟脚本的外部消息', title: '冒烟外部通知' } });
  assert(receive.status === 200 && receive.data?.ok === true, `notify receive=${receive.status} ${receive.text}`);
  const notifications = await admin.get('/api/notifications?limit=10');
  assert(notifications.status === 200 && notifications.data?.items?.some((n) => n.title === '冒烟外部通知'), `notifications list=${notifications.status} ${notifications.text}`);

  step('share create + public access');
  const share = await admin.post('/api/shares', { kind: 'note', target: note.data.id });
  assert(share.status === 201 && share.data?.token, `create share=${share.status} ${share.text}`);
  const pubShare = await anon.get(`/api/public/shares/${share.data.token}`);
  assert(pubShare.status === 200, `public share=${pubShare.status} ${pubShare.text}`);
  const revoke = await admin.del(`/api/shares/${share.data.id}`);
  assert(revoke.status === 204, `revoke share=${revoke.status}`);
  const gone = await anon.get(`/api/public/shares/${share.data.token}`);
  assert(gone.status === 404, `revoked share=${gone.status}`);

  step('subsonic ping (error envelope HTTP 200)');
  const ping = await anon.get('/rest/ping?u=admin&p=definitely-wrong');
  assert(ping.status === 200, `subsonic HTTP=${ping.status}`);
  assert(ping.text.includes('subsonic-response'), 'subsonic response envelope');

  step('admin overview + users + logs/stats');
  const overview = await admin.get('/api/admin/overview');
  assert(overview.status === 200 && overview.data?.app?.users?.total >= 1, `overview=${overview.status} ${overview.text}`);
  const users = await admin.get('/api/admin/users?page=1&pageSize=10');
  assert(users.status === 200 && Array.isArray(users.data?.items), `admin users=${users.status}`);
  const logs = await admin.get('/api/admin/logs?limit=10');
  assert(logs.status === 200 && Array.isArray(logs.data?.items), `admin logs=${logs.status}`);

  step('ssh tree + quick list');
  const sshTree = await admin.get('/api/ssh/tree');
  assert(sshTree.status === 200, `ssh tree=${sshTree.status} ${sshTree.text}`);
  const quick = await admin.get('/api/ssh/quick');
  assert(quick.status === 200, `ssh quick=${quick.status}`);

  console.log(`[smoke] 通过 ${steps.length} 个步骤`);
}

main().catch((err) => {
  console.error('[smoke] 失败：', err?.stack || err);
  process.exit(1);
});
