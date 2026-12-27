import {
  BASE,
  gotoDesktop,
  openApp,
  sleep,
  until,
  assert,
  uniqueName,
  dialogByTitle,
  waitToast,
} from '../lib.mjs';

async function shareList(api, query = '') {
  const r = await api.get(`/api/shares?page=1&pageSize=100${query}`);
  return r.data;
}
function rows(win) {
  return win.locator('.shares-app .h-share-list .row');
}
function rowByTitle(win, title) {
  return rows(win).filter({ hasText: title }).first();
}
async function openRowMenu(page, row) {
  await row.hover();
  await row.locator('.actions button[aria-label="更多"]').click();
  await page.locator('.n-dropdown-menu').last().waitFor({ state: 'visible', timeout: 4000 });
}
async function pickOption(page, text) {
  await page.locator('.n-dropdown-option').filter({ hasText: text }).last().click();
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(350);
}

export default function register(suite) {
  suite.test('分享：列表与筛选、复制链接、多选模式', async (t) => {
    const page = await t.page({ contextOptions: { permissions: ['clipboard-read', 'clipboard-write'] } });
    const data = await shareList(t.api);
    assert(data.items.length >= 5, 'seed shares >= 5, got ' + data.items.length);
    await gotoDesktop(page);
    const win = await openApp(page, '分享');
    const app = win.locator('.shares-app');
    await rows(win).first().waitFor({ state: 'visible', timeout: 10000 });

    // 头部额度与底部总数
    const quota = await app.locator('.quota').innerText();
    assert(/本月已创建 \d+/.test(quota), 'quota text: ' + quota);
    await until(async () => (await app.locator('.status-foot .foot-count').innerText()).includes(`共 ${data.total} 条分享`), { label: 'foot total matches API', timeout: 6000 });
    assert((await rows(win).count()) === data.items.length, 'all rows rendered');

    // seed 行内容：kind 标签 + 密码徽标
    const row002 = rowByTitle(win, '测试数据笔记 002');
    await row002.waitFor({ state: 'visible', timeout: 6000 });
    assert((await row002.locator('.kind').innerText()).trim() === '笔记', 'seed 002 kind label');
    assert((await row002.locator('.badge').count()) === 0, 'seed 002 no password badge');
    const row003 = rowByTitle(win, '测试数据笔记 003');
    assert((await row003.locator('.badge').innerText()).includes('密码'), 'seed 003 password badge');
    assert((await row003.locator('.meta').innerText()).includes('次访问'), 'meta shows views');

    // 筛选：笔记
    await app.locator('.filters .filter').filter({ hasText: /^笔记$/ }).click();
    await until(async () => {
      const kinds = await app.locator('.h-share-list .row .kind').allInnerTexts();
      return kinds.length > 0 && kinds.every((k) => k.trim() === '笔记' || k.trim() === '笔记分类');
    }, { label: 'notes filter shows note rows only', timeout: 6000 });
    // 筛选：书签 / 歌单 / 文件 空态
    for (const label of ['书签', '歌单', '文件']) {
      await app.locator('.filters .filter').filter({ hasText: new RegExp(`^${label}$`) }).click();
      await until(async () => (await app.innerText()).includes('这个分类还没有分享'), { label: `${label} filter empty`, timeout: 6000 });
      assert((await rows(win).count()) === 0, `${label} filter no rows`);
    }
    // 回到全部
    await app.locator('.filters .filter').filter({ hasText: /^全部$/ }).click();
    await until(async () => (await rows(win).count()) === data.items.length, { label: 'all filter back', timeout: 6000 });

    // 刷新按钮
    await app.locator('.head button[aria-label="刷新"]').click();
    await until(async () => (await app.locator('.head button[aria-label="刷新"]').getAttribute('class')).includes('n-button'), { label: 'refresh clickable', timeout: 4000 });

    // 复制链接
    await row002.hover();
    await row002.locator('.actions button[aria-label="复制链接"]').click();
    await waitToast(page, '分享链接已复制');
    const clip = await page.evaluate(() => navigator.clipboard.readText().catch(() => ''));
    const item002 = data.items.find((x) => x.title === '测试数据笔记 002');
    assert(clip.includes(item002.url), `clipboard has share url: ${clip}`);

    // 多选模式
    await app.locator('.head button[aria-label="多选"]').click();
    await until(async () => (await app.locator('.h-share-list .row .pick').count()) === data.items.length, { label: 'select mode shows pick checkboxes', timeout: 5000 });
    await row002.locator('.pick').click();
    const bar = win.locator('.selection-bar');
    await bar.waitFor({ state: 'visible', timeout: 5000 });
    await until(async () => (await bar.innerText()).includes('已选 1 条'), { label: 'selection bar count 1', timeout: 5000 });
    assert((await row002.getAttribute('class')).includes('selected'), 'selected row highlighted');
    // 退出多选（取消按钮）
    await bar.locator('.selection-clear').click();
    await until(async () => (await app.locator('.h-share-list .row .pick').count()) === 0 && (await bar.count()) === 0, { label: 'select mode exited', timeout: 5000 });
    await t.shot('shares-list', page);
    await closeWin(win);
  });

  suite.test('分享：创建分享、编辑密码与有效期、取消与批量取消', async (t) => {
    const page = await t.page();
    const noteTitle = uniqueName('E2E分享笔记');
    const note = await t.api.post('/api/notes', { title: noteTitle, content: '# ' + noteTitle + '\n\n正文 e2e' });
    const noteId = note.data.id;
    const shareIds = [];
    try {
      const created = await t.api.post('/api/shares', { kind: 'note', target: noteId });
      const share = created.data;
      shareIds.push(share.id);
      assert(share.url.startsWith('/s/'), 'created share url: ' + share.url);

      await gotoDesktop(page);
      const win = await openApp(page, '分享');
      const app = win.locator('.shares-app');
      await rows(win).first().waitFor({ state: 'visible', timeout: 10000 });
      // 等待实时刷新或手动刷新出现新分享
      await app.locator('.head button[aria-label="刷新"]').click();
      const row = rowByTitle(win, noteTitle);
      await row.waitFor({ state: 'visible', timeout: 8000 });
      assert((await row.locator('.meta').innerText()).includes('永久有效'), 'new share permanent');

      // 编辑分享：设置 1 天有效期 + 密码
      await openRowMenu(page, row);
      await pickOption(page, '编辑分享');
      let dlg = dialogByTitle(page, '编辑分享');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      assert((await dlg.locator('.badge').innerText()).includes('无密码'), 'edit dialog badge no password');
      await dlg.locator('.n-form-item').filter({ hasText: '有效期' }).locator('.h-select-trigger').click();
      await page.locator('.h-select-option').filter({ hasText: '1 天' }).last().click();
      await dlg.locator('.n-form-item').filter({ hasText: '访问密码' }).locator('input').first().fill('e2epass123');
      await t.shot('share-edit-dialog', page);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 6000 });
      await until(async () => {
        const list = await shareList(t.api);
        const cur = list.items.find((x) => x.id === share.id);
        return cur && cur.hasPassword === true && typeof cur.expiresAt === 'number' && cur.expiresAt > Date.now();
      }, { label: 'share updated with password and expiry', timeout: 8000 });
      await waitToast(page, '分享已更新');
      await until(async () => (await row.locator('.badge').count()) > 0 && (await row.locator('.meta').innerText()).includes('至 '), { label: 'row reflects password + expiry', timeout: 6000 });
      // 复制链接 toast 仍为复制链接（改密码不换 token）
      const afterEdit = (await shareList(t.api)).items.find((x) => x.id === share.id);
      assert(afterEdit.token === share.token, 'token unchanged when not expired');

      // 再次编辑：移除密码 + 永久有效
      await openRowMenu(page, row);
      await pickOption(page, '编辑分享');
      dlg = dialogByTitle(page, '编辑分享');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      assert((await dlg.locator('.badge').innerText()).includes('有密码'), 'edit dialog badge has password');
      await dlg.locator('.n-form-item').filter({ hasText: '有效期' }).locator('.h-select-trigger').click();
      await page.locator('.h-select-option').filter({ hasText: '永久有效' }).last().click();
      await dlg.locator('.n-checkbox').filter({ hasText: '移除访问密码' }).click();
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 6000 });
      await until(async () => {
        const cur = (await shareList(t.api)).items.find((x) => x.id === share.id);
        return cur && cur.hasPassword === false && cur.expiresAt === null;
      }, { label: 'share password removed and permanent', timeout: 8000 });
      await until(async () => (await row.locator('.badge').count()) === 0 && (await row.locator('.meta').innerText()).includes('永久有效'), { label: 'row reflects removal', timeout: 6000 });

      // 取消分享
      await openRowMenu(page, row);
      await pickOption(page, '取消分享');
      const revokeDlg = page.locator('.n-dialog').filter({ hasText: '确定取消' }).last();
      await revokeDlg.waitFor({ state: 'visible', timeout: 5000 });
      await revokeDlg.getByRole('button', { name: '取消分享', exact: true }).click();
      await until(async () => !(await shareList(t.api)).items.some((x) => x.id === share.id), { label: 'share revoked', timeout: 8000 });
      await until(async () => (await rowByTitle(win, noteTitle).count()) === 0, { label: 'revoked row removed', timeout: 6000 });
      const gone = await t.api.get(`/api/public/shares/${share.token}`, { allowError: true });
      assert(gone.status >= 400, 'revoked public share unavailable: ' + gone.status);

      // 批量取消两条分享
      const s2 = (await t.api.post('/api/shares', { kind: 'note', target: noteId })).data;
      const s3 = (await t.api.post('/api/shares', { kind: 'note', target: noteId })).data;
      shareIds.push(s2.id, s3.id);
      await app.locator('.head button[aria-label="刷新"]').click();
      const r2 = rowByTitle(win, noteTitle);
      await until(async () => (await rows(win).filter({ hasText: noteTitle }).count()) === 2, { label: 'two shares visible', timeout: 8000 });
      await app.locator('.head button[aria-label="多选"]').click();
      await until(async () => (await app.locator('.h-share-list .row .pick').count()) > 0, { label: 'multi select mode', timeout: 5000 });
      const picks = app.locator('.h-share-list .row').filter({ hasText: noteTitle }).locator('.pick');
      await picks.nth(0).click();
      await picks.nth(1).click();
      const bar = win.locator('.selection-bar');
      await bar.waitFor({ state: 'visible', timeout: 5000 });
      await until(async () => (await bar.innerText()).includes('已选 2 条'), { label: 'two selected', timeout: 5000 });
      await bar.locator('.selection-actions button').filter({ hasText: '取消分享' }).click();
      const batchDlg = page.locator('.n-dialog').filter({ hasText: '确定取消选中的 2 条分享' }).last();
      await batchDlg.waitFor({ state: 'visible', timeout: 5000 });
      await batchDlg.getByRole('button', { name: '全部取消', exact: true }).click();
      await until(async () => {
        const ids = (await shareList(t.api)).items.map((x) => x.id);
        return !ids.includes(s2.id) && !ids.includes(s3.id);
      }, { label: 'batch revoked shares', timeout: 8000 });
      await until(async () => (await rows(win).filter({ hasText: noteTitle }).count()) === 0, { label: 'batch revoked rows removed', timeout: 8000 });
      await t.shot('shares-after-revoke', page);
      await closeWin(win);
    } finally {
      for (const id of shareIds) {
        await t.api.del(`/api/shares/${id}`, undefined, { allowError: true }).catch(() => {});
      }
      await t.api.del(`/api/notes/${noteId}`, undefined, { allowError: true }).catch(() => {});
    }
  });

  suite.test('分享：公开分享页未登录访问、密码解锁与失效链接', async (t) => {
    const noteTitle = uniqueName('E2E公开笔记');
    const note = await t.api.post('/api/notes', { title: noteTitle, content: '# ' + noteTitle + '\n\n这是公开分享正文 E2E\n\n- 列表项一\n- 列表项二' });
    const noteId = note.data.id;
    const share = (await t.api.post('/api/shares', { kind: 'note', target: noteId })).data;
    const locked = (await t.api.post('/api/shares', { kind: 'note', target: noteId, password: 'lockpass123' })).data;
    const lockedId = locked.id;
    try {
      // 未登录直接访问无密码分享
      const page = await t.page({ login: false });
      const res = await page.goto(`${BASE}${share.url}`, { waitUntil: 'domcontentloaded' });
      assert(res && res.status() < 400, 'share page loads: ' + (res && res.status()));
      const root = page.locator('.h-share-page');
      await root.locator('.note h2').waitFor({ state: 'visible', timeout: 10000 });
      assert((await root.locator('.note h2').innerText()) === noteTitle, 'public share shows note title');
      assert((await root.locator('.note-preview').innerText()).includes('这是公开分享正文 E2E'), 'public share renders markdown body');
      assert((await root.locator('.note-preview').innerText()).includes('列表项一'), 'public share renders list');
      assert((await root.innerText()).includes('通过链接访问的内容'), 'share page brand header');
      await t.shot('share-public-note', page);

      // 未登录访问需密码分享
      await page.goto(`${BASE}${locked.url}`, { waitUntil: 'domcontentloaded' });
      await root.locator('form.password').waitFor({ state: 'visible', timeout: 10000 });
      assert((await root.innerText()).includes('这个分享需要密码'), 'locked share shows password form');
      assert(!(await root.innerText()).includes('这是公开分享正文 E2E'), 'locked share hides body before unlock');
      // 错误密码
      await root.locator('form.password input').fill('wrongpass');
      await root.locator('form.password button[type="submit"]').click();
      await until(async () => (await root.locator('.hint.error').count()) > 0, { label: 'wrong password error shown', timeout: 8000 });
      assert((await root.locator('form.password').count()) > 0, 'still on password form after wrong password');
      // 正确密码
      await root.locator('form.password input').fill('lockpass123');
      await root.locator('form.password button[type="submit"]').click();
      await root.locator('.note h2').waitFor({ state: 'visible', timeout: 10000 });
      assert((await root.locator('.note-preview').innerText()).includes('这是公开分享正文 E2E'), 'unlocked share shows body');
      await t.shot('share-public-unlocked', page);

      // 失效链接（不存在的 token）
      const bad = await page.goto(`${BASE}/s/01NOTAREALTOKEN000000000000`, { waitUntil: 'domcontentloaded' });
      await root.locator('.hint.error').waitFor({ state: 'visible', timeout: 10000 });
      assert(bad.status() < 500, 'invalid token not 5xx: ' + bad.status());

      // 登录的其他用户（demo）访问公开分享：显示保存按钮
      const demoPage = await t.page({ creds: { username: 'demo_friend_001', password: 'demo-pass-1234' } });
      await demoPage.goto(`${BASE}${share.url}`, { waitUntil: 'domcontentloaded' });
      const demoRoot = demoPage.locator('.h-share-page');
      await demoRoot.locator('.note h2').waitFor({ state: 'visible', timeout: 10000 });
      const saveBtn = demoRoot.locator('.note .save-btn').filter({ hasText: '保存到我的笔记' });
      await saveBtn.waitFor({ state: 'visible', timeout: 5000 });
      await t.shot('share-public-other-user', demoPage);
    } finally {
      await t.api.del(`/api/shares/${share.id}`, undefined, { allowError: true }).catch(() => {});
      await t.api.del(`/api/shares/${lockedId}`, undefined, { allowError: true }).catch(() => {});
      await t.api.del(`/api/notes/${noteId}`, undefined, { allowError: true }).catch(() => {});
    }
  });
}
