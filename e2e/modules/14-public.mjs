import path from 'node:path';
import fs from 'node:fs';
import {
  BASE,
  API_BASE,
  FIXTURES,
  gotoDesktop,
  dismissWelcome,
  sleep,
  until,
  assert,
  waitToast,
  ensureFixtures,
  makePng,
} from '../lib.mjs';

function tag() {
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
}

function formDialog(page, title) {
  return page.locator('.n-modal').filter({ hasText: title }).last();
}

async function listBookmarks(api, q) {
  const r = await api.get(`/api/bookmarks/list?limit=100&q=${encodeURIComponent(q)}`);
  return r.data.items || [];
}

export default function register(suite) {
  suite.test('公共页面：/ui 组件预览、/addbmk 错误态与快速添加书签、404', async (t) => {
    ensureFixtures();
    const ts = tag();
    const bookmarkTitle = `E2E快速书签-${ts}`;
    const bookmarkUrl = `https://example.com/e2e-addbmk-${ts}`;
    let bookmarkId = null;
    try {
      // /ui 需要登录
      const anon = await t.page({ login: false });
      await anon.goto(`${BASE}/ui`, { waitUntil: 'domcontentloaded' });
      await anon.waitForURL(/\/login/, { timeout: 10000 });
      await anon.getByPlaceholder('用户名').waitFor({ state: 'visible' });

      const page = await t.page();
      await page.goto(`${BASE}/ui`, { waitUntil: 'domcontentloaded' });
      const ui = page.locator('.ui-page');
      await ui.waitFor({ state: 'visible', timeout: 10000 });
      assert((await ui.locator('h1').innerText()).includes('Haven UI 组件'), 'ui hero title');
      assert((await ui.locator('.ui-card').count()) >= 6, 'ui cards rendered: ' + (await ui.locator('.ui-card').count()));
      const uiText = await ui.innerText();
      for (const word of ['表单弹窗', '搜索框', '输入框与选择器', '按钮', '滚动文本', '批量操作']) {
        assert(uiText.includes(word), `ui kit shows ${word}`);
      }

      // 打开表单弹窗并提交（触发预览 toast，不保存）
      await ui.getByRole('button', { name: '打开表单弹窗', exact: true }).click();
      const dlg = formDialog(page, '表单弹窗预览');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.locator('input[placeholder="请输入名称"]').fill('E2E UI 预览');
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '这是 UI 预览，不会保存');
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });

      // 搜索框回车 toast
      const search = ui.locator('input[placeholder="搜索名称…"]');
      await search.fill('abc');
      await search.press('Enter');
      await waitToast(page, '搜索');
      // 下拉选择交互
      const inputCard = ui.locator('.ui-card').filter({ hasText: '输入框与选择器' });
      const select = inputCard.locator('.h-select').first();
      await select.locator('.h-select-trigger').click();
      await page
        .locator('.h-select-option:visible')
        .filter({ has: page.locator('.h-select-option-label', { hasText: /^管理员$/ }) })
        .first()
        .click();
      await until(async () => (await select.locator('.h-select-value').innerText()).includes('管理员'), {
        label: 'ui select changed',
      });
      // 复选框与开关
      const cb = ui.locator('.ui-inline .n-checkbox');
      const cbBefore = await cb.getAttribute('class');
      await cb.click();
      assert((await cb.getAttribute('class')) !== cbBefore, 'checkbox toggles');
      const sw = ui.locator('.ui-inline .n-switch');
      const swBefore = await sw.getAttribute('class');
      await sw.click();
      assert((await sw.getAttribute('class')) !== swBefore, 'switch toggles');
      // 内联 SelectionBar
      await ui.locator('.selection-all').click();
      await waitToast(page, '全选');
      await ui.locator('.selection-clear').click();
      await waitToast(page, '清空');
      // ToolButton
      await ui.locator('.ui-card').filter({ hasText: '按钮' }).locator('button[title="新建"]').click();
      await waitToast(page, '新建');
      await t.shot('ui-kit-page', page);

      // 404 页面（登录态）
      await page.goto(`${BASE}/no-such-page-${ts}`, { waitUntil: 'domcontentloaded' });
      const notFound = page.locator('.notfound');
      await notFound.waitFor({ state: 'visible', timeout: 10000 });
      assert((await notFound.locator('.code').innerText()).trim() === '404', '404 code shown');
      assert((await notFound.innerText()).includes('这只猫把页面叼走了'), '404 text shown');
      await t.shot('not-found-page', page);
      await notFound.getByRole('button', { name: '回到猫窝', exact: true }).click();
      await page.waitForURL(`${BASE}/`, { timeout: 10000 });
      await page.locator('.desktop').waitFor({ state: 'visible', timeout: 10000 });
      await dismissWelcome(page);

      // /addbmk：缺少网址
      await page.goto(`${BASE}/addbmk`, { waitUntil: 'domcontentloaded' });
      let err = page.locator('.quick-add-error');
      await err.waitFor({ state: 'visible', timeout: 8000 });
      assert((await err.innerText()).includes('猫没看到要保存的网址'), 'addbmk missing url error');
      assert((await err.getByRole('button', { name: '关闭窗口', exact: true }).count()) === 1, 'close window button');
      assert((await err.getByRole('button', { name: '回到桌面', exact: true }).count()) === 1, 'back to desktop button');
      assert((await err.locator('.raw-target').count()) === 0, 'no raw target when missing');
      await err.getByRole('button', { name: '回到桌面', exact: true }).click();
      await page.waitForURL(`${BASE}/`, { timeout: 10000 });
      await page.locator('.desktop').waitFor({ state: 'visible', timeout: 10000 });
      await dismissWelcome(page);

      // /addbmk：协议错误 & 格式错误
      await page.goto(`${BASE}/addbmk?url=${encodeURIComponent('ftp://example.com/file')}`, { waitUntil: 'domcontentloaded' });
      err = page.locator('.quick-add-error');
      await err.waitFor({ state: 'visible', timeout: 8000 });
      assert((await err.innerText()).includes('猫只保存网页地址'), 'addbmk protocol error');
      assert((await err.locator('.raw-target').innerText()).includes('ftp://example.com/file'), 'raw target shown');

      await page.goto(`${BASE}/addbmk?url=not-a-valid-url`, { waitUntil: 'domcontentloaded' });
      err = page.locator('.quick-add-error');
      await err.waitFor({ state: 'visible', timeout: 8000 });
      assert((await err.innerText()).includes('这个网址猫看不懂'), 'addbmk malformed error');

      // /addbmk：有效网址 -> 预填弹窗 -> 添加书签
      await page.goto(`${BASE}/addbmk?url=${encodeURIComponent(bookmarkUrl)}`, { waitUntil: 'domcontentloaded' });
      const dlgAdd = formDialog(page, '添加书签');
      await dlgAdd.waitFor({ state: 'visible', timeout: 10000 });
      const urlInput = dlgAdd.locator('input[placeholder="https://example.com"]');
      assert((await urlInput.inputValue()) === bookmarkUrl, 'addbmk prefilled url: ' + (await urlInput.inputValue()));
      // 先填标题，避免触发网址输入框失焦抓取外网元数据
      await dlgAdd.locator('input[placeholder="留空则使用域名"]').fill(bookmarkTitle);
      await dlgAdd.locator('textarea[placeholder="可选"]').fill('通过 /addbmk 快速添加 E2E');
      await dlgAdd.locator('input[placeholder="用逗号分隔"]').fill('e2e,快速添加');
      await dlgAdd.getByRole('button', { name: '添加', exact: true }).click();
      const created = await until(async () => {
        const items = await listBookmarks(t.api, bookmarkTitle);
        return items.find((b) => b.title === bookmarkTitle) || null;
      }, { label: 'bookmark created from /addbmk', timeout: 12000 });
      bookmarkId = created.id;
      assert(created.url === bookmarkUrl, 'bookmark url saved: ' + created.url);
      assert(created.description === '通过 /addbmk 快速添加 E2E', 'bookmark description saved');
      assert(created.tags.includes('e2e') && created.tags.includes('快速添加'), 'bookmark tags saved: ' + JSON.stringify(created.tags));

      // 保存后关闭页面并回到桌面（允许页面被 window.close 关闭）
      await sleep(600);
      if (!page.isClosed()) {
        await until(async () => page.url() === `${BASE}/` || page.url().endsWith('/'), {
          label: 'addbmk returns to home',
          timeout: 6000,
        });
        await page.locator('.desktop').waitFor({ state: 'visible', timeout: 10000 });
        await dismissWelcome(page);
      }
      await t.shot('addbmk-result', page.isClosed() ? undefined : page).catch(() => {});
    } finally {
      if (bookmarkId) {
        await t.api.del(`/api/bookmarks/${bookmarkId}`, undefined, { allowError: true });
        await t.api.del(`/api/bookmarks/trash/${bookmarkId}`, undefined, { allowError: true });
      } else {
        // 兜底按标题查找清理
        const items = await listBookmarks(t.api, bookmarkTitle).catch(() => []);
        for (const b of items) {
          await t.api.del(`/api/bookmarks/${b.id}`, undefined, { allowError: true });
          await t.api.del(`/api/bookmarks/trash/${b.id}`, undefined, { allowError: true });
        }
      }
    }
  });

  suite.test('公开资源：/i/:id 图床直链、/api/public 壁纸 API 与 API Key 鉴权', async (t) => {
    ensureFixtures();
    const ts = tag();
    const cfg0 = (await t.api.get('/api/admin/config')).data;
    const pub0 = cfg0.publicApi;
    const imgFile = path.join(FIXTURES, `e2e-public-img-${ts}.png`);
    const wpFile = path.join(FIXTURES, `e2e-public-wp-${ts}.png`);
    const salt = parseInt(ts.slice(-2), 36) || 7;
    fs.writeFileSync(imgFile, makePng(24, 20, [(30 + salt * 3) % 255, (120 + salt) % 255, 210, 255]));
    fs.writeFileSync(wpFile, makePng(36, 24, [210, (80 + salt * 5) % 255, (140 + salt * 2) % 255, 255]));
    let imageId = null;
    let wallpaperId = null;
    let token = null;
    const restorePublicConfig = async () => {
      await t.api.put(
        '/api/admin/config',
        {
          publicApi: {
            enabled: pub0.enabled,
            allowAnonymous: pub0.allowAnonymous,
            rateLimitPerMinute: pub0.rateLimitPerMinute,
            randomWallpaper: pub0.randomWallpaper,
            favicon: pub0.favicon,
          },
        },
        { allowError: true },
      );
    };
    try {
      /* ---------------- /i/:id 图床公开直链 ---------------- */
      const imgRes = await t.api.upload('/api/images/upload', imgFile, { title: `E2E公开图-${ts}` });
      assert(imgRes.status === 201, 'image upload status ' + imgRes.status + ': ' + imgRes.text.slice(0, 160));
      imageId = imgRes.data.id;
      assert(imageId, 'uploaded image id');

      const pubImg = await fetch(`${API_BASE}/i/${imageId}`);
      assert(pubImg.status === 200, '/i/:id status ' + pubImg.status);
      assert((pubImg.headers.get('content-type') || '').startsWith('image/'), '/i/:id content-type: ' + pubImg.headers.get('content-type'));
      const imgBytes = Buffer.from(await pubImg.arrayBuffer());
      assert(imgBytes.length > 20 && imgBytes[0] === 0x89 && imgBytes[1] === 0x50, '/i/:id returns PNG bytes');
      await pubImg.arrayBuffer().catch(() => {});

      const thumbRes = await fetch(`${API_BASE}/i/${imageId}/thumb`);
      assert(thumbRes.status === 200, '/i/:id/thumb status ' + thumbRes.status);
      assert((thumbRes.headers.get('content-type') || '').startsWith('image/'), 'thumb content-type');

      const rangeRes = await fetch(`${API_BASE}/i/${imageId}`, { headers: { Range: 'bytes=0-3' } });
      assert(rangeRes.status === 206, '/i/:id Range status ' + rangeRes.status);
      assert((await rangeRes.arrayBuffer()).byteLength === 4, 'Range returns 4 bytes');

      const badImg = await fetch(`${API_BASE}/i/not-a-valid-id`);
      assert(badImg.status === 404, 'invalid /i id status ' + badImg.status);

      // 私有图床接口仍需登录
      const privImg = await fetch(`${API_BASE}/api/images/file/${imageId}`);
      assert(privImg.status === 401, 'private image file requires auth, got ' + privImg.status);

      /* ---------------- /api/public 壁纸与 API Key ---------------- */
      // 关闭公开 API 时返回 404 接口不存在
      await restorePublicConfig();
      const disabled = await fetch(`${API_BASE}/api/public/wallpapers/random?format=json`);
      assert(disabled.status === 404, 'public api disabled should 404, got ' + disabled.status);

      // 启用公开 API（必须 Key），上传公开壁纸，轮换 Key
      await t.api.put('/api/admin/config', {
        publicApi: {
          enabled: true,
          allowAnonymous: false,
          rateLimitPerMinute: 100,
          randomWallpaper: true,
          favicon: true,
        },
      });
      const wpRes = await t.api.upload('/api/wallpapers/upload', wpFile, {
        type: 'desktop',
        title: `E2E公开壁纸-${ts}`,
        visibility: 'public',
      });
      assert(wpRes.status === 201, 'wallpaper upload status ' + wpRes.status + ': ' + wpRes.text.slice(0, 160));
      wallpaperId = wpRes.data.id;
      assert(wallpaperId, 'uploaded wallpaper id');
      const rotated = await t.api.post('/api/admin/public-api/rotate', {});
      token = rotated.data.token;
      assert(token && token.startsWith('hapi_'), 'public api token rotated');

      // 无 Key / 错误 Key
      const noKey = await fetch(`${API_BASE}/api/public/wallpapers/random?format=json`);
      assert(noKey.status === 401, 'public api without key should 401, got ' + noKey.status);
      const noKeyBody = await noKey.json();
      assert(noKeyBody.code === 'PUBLIC_API_AUTH', 'no key problem code: ' + JSON.stringify(noKeyBody));
      const wrongKey = await fetch(`${API_BASE}/api/public/wallpapers/random?format=json`, {
        headers: { 'X-API-Key': 'wrong-key' },
      });
      assert(wrongKey.status === 401, 'public api wrong key should 401, got ' + wrongKey.status);

      // 正确 Key -> JSON
      const jsonResp = await fetch(`${API_BASE}/api/public/wallpapers/random?type=desktop&format=json`, {
        headers: { 'X-API-Key': token },
      });
      if (jsonResp.status !== 200) {
        throw new Error('public random json status ' + jsonResp.status + ': ' + (await jsonResp.text()).slice(0, 200));
      }
      const json = await jsonResp.json();
      assert(json.url === `/api/public/wallpapers/${json.id}/file`, 'public wallpaper json url: ' + JSON.stringify(json).slice(0, 200));
      assert(json.type === 'desktop', 'public wallpaper type desktop');
      assert(jsonResp.headers.get('access-control-allow-origin') === '*', 'public CORS header');
      assert(jsonResp.headers.get('x-robots-tag') === 'noindex', 'public x-robots-tag');
      assert((jsonResp.headers.get('cache-control') || '').startsWith('private') || jsonResp.headers.get('cache-control') === 'no-store', 'public json cache-control');

      // Key 可走 X-API-Key / Bearer / query，返回图片
      const fileWithBearer = await fetch(`${API_BASE}${json.url}`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      assert(fileWithBearer.status === 200, 'public file via bearer status ' + fileWithBearer.status);
      assert((fileWithBearer.headers.get('content-type') || '').startsWith('image/'), 'public file content-type');
      const fileBytes = Buffer.from(await fileWithBearer.arrayBuffer());
      assert(fileBytes.length > 20 && fileBytes[0] === 0x89, 'public file returns image bytes');

      const randomImg = await fetch(`${API_BASE}/api/public/wallpapers/random`, {
        headers: { 'X-API-Key': token },
      });
      assert(randomImg.status === 200, 'public random image status ' + randomImg.status);
      assert((randomImg.headers.get('content-type') || '').startsWith('image/'), 'random image content-type');
      assert(randomImg.headers.get('cache-control') === 'no-store', 'random image no-store');
      await randomImg.arrayBuffer();

      const queryKey = await fetch(`${API_BASE}${json.url}?key=${encodeURIComponent(token)}`);
      assert(queryKey.status === 200, 'public file via query key status ' + queryKey.status);
      await queryKey.arrayBuffer();

      // favicon 参数校验（不访问外网）
      const favMissing = await fetch(`${API_BASE}/api/public/favicon`, {
        headers: { 'X-API-Key': token },
      });
      assert(favMissing.status === 400, 'public favicon missing url should 400, got ' + favMissing.status);
      assert((await favMissing.text()).includes('url'), 'favicon error mentions url');

      // 允许匿名访问
      await t.api.put('/api/admin/config', { publicApi: { allowAnonymous: true } });
      const anonResp = await fetch(`${API_BASE}/api/public/wallpapers/random?format=json`);
      assert(anonResp.status === 200, 'public api anonymous status ' + anonResp.status);
      const anonJson = await anonResp.json();
      assert(anonJson.url && anonJson.url.startsWith('/api/public/wallpapers/'), 'anonymous returns wallpaper json');
      assert((anonResp.headers.get('cache-control') || '').includes('no-store'), 'anonymous response no-store');

      // 关闭随机壁纸功能 -> 404 接口不存在
      await t.api.put('/api/admin/config', { publicApi: { randomWallpaper: false } });
      const randomOff = await fetch(`${API_BASE}/api/public/wallpapers/random?format=json`, {
        headers: { 'X-API-Key': token },
      });
      assert(randomOff.status === 404, 'random wallpaper disabled should 404, got ' + randomOff.status);
      assert((await randomOff.text()).includes('接口不存在'), 'disabled detail 接口不存在');

      // 恢复配置并验证关闭后公开接口 404
      await restorePublicConfig();
      const finalCheck = await fetch(`${API_BASE}/api/public/wallpapers/random?format=json`, {
        headers: { 'X-API-Key': token },
      });
      assert(
        finalCheck.status === (pub0.enabled ? 200 : 404),
        `restored baseline public api expected ${pub0.enabled ? 200 : 404}, got ${finalCheck.status}`,
      );
    } finally {
      await restorePublicConfig();
      if (wallpaperId) {
        await t.api.del(`/api/wallpapers/${wallpaperId}`, undefined, { allowError: true });
        await t.api.post('/api/wallpapers/trash/purge', { ids: [wallpaperId] }, { allowError: true });
      }
      if (imageId) {
        await t.api.del(`/api/images/${imageId}`, undefined, { allowError: true });
        await t.api.post('/api/images/trash/purge', { ids: [imageId] }, { allowError: true });
      }
      try {
        fs.rmSync(imgFile, { force: true });
        fs.rmSync(wpFile, { force: true });
      } catch {}
    }
  });
}
