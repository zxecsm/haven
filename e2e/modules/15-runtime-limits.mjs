import fs from 'node:fs';
import path from 'node:path';
import {
  gotoDesktop,
  openApp,
  until,
  assert,
  dialogByTitle,
  waitToast,
  ensureFixtures,
  FIXTURES,
  makePng,
  sleep,
} from '../lib.mjs';

async function waitTaskDone(api, taskId, timeout = 15000) {
  return until(async () => {
    const res = await api.get(`/api/tasks/${taskId}`, undefined, { allowError: true });
    if (res.status !== 200) return false;
    const status = res.data?.status;
    return status === 'done' || status === 'error' || status === 'cancelled' || status === 'interrupted' ? res.data : false;
  }, { label: `task ${taskId} finished`, timeout });
}

export default function register(suite) {
  suite.test('运行时上限：书签/搜索图标上限随配置下发，搜索图标上传按新上限拦截', async (t) => {
    ensureFixtures();
    const cfg0 = (await t.api.get('/api/admin/config')).data;
    const original = cfg0.bookmarks.maxIconKb;
    const smallKb = 16;
    const iconPath = path.join(FIXTURES, 'e2e-icon-oversize.png');
    fs.writeFileSync(iconPath, makePng(128, 128, [40, 140, 220, 255]));
    const bigBuffer = fs.readFileSync(iconPath);
    assert(bigBuffer.length > smallKb * 1024, 'fixture icon should exceed the test limit: ' + bigBuffer.length);

    const page = await t.page();
    try {
      await t.api.put('/api/admin/config', { bookmarks: { maxIconKb: smallKb } });
      await until(async () => (await t.api.get('/api/admin/config')).data.bookmarks.maxIconKb === smallKb, {
        label: 'bookmarks.maxIconKb saved',
      });

      const limits = (await t.api.get('/api/users/limits')).data;
      assert(
        limits.bookmarkIconMaxBytes === smallKb * 1024,
        'limits.bookmarkIconMaxBytes follows config: ' + limits.bookmarkIconMaxBytes,
      );

      const upload = await t.api.post(
        '/api/bookmarks/icon',
        { data: bigBuffer.toString('base64'), mime: 'image/png' },
        { allowError: true },
      );
      assert(upload.status === 400, 'oversize bookmark icon rejected by API, got ' + upload.status);
      assert(String(upload.text).includes(`${smallKb}KB`), 'server error mentions configured limit: ' + upload.text.slice(0, 120));

      await gotoDesktop(page);
      const win = await openApp(page, '搜索');
      const app = win.locator('.search-app');
      await app.locator('.engine-select-btn').waitFor({ state: 'visible', timeout: 10000 });
      await app.locator('.engine-select-btn').click();
      await app.locator('.engine-menu-manage').click();
      const dlg = dialogByTitle(page, '搜索引擎管理');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '添加搜索引擎', exact: true }).click();
      const form = dlg.locator('.engine-form');
      await form.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.locator('input[type="file"][accept*="image"]').setInputFiles(iconPath);
      await waitToast(page, `图标不能超过 ${smallKb}KB`, 6000);
      await sleep(250);
      const toasts = await page.locator('.n-message').allInnerTexts();
      assert(
        !toasts.some((text) => text.includes('图标已上传')),
        'oversize icon should not report upload success: ' + toasts.join(' | '),
      );
      await t.shot('icon-limit-toast', page);
    } finally {
      await page.keyboard.press('Escape').catch(() => {});
      await t.api.put('/api/admin/config', { bookmarks: { maxIconKb: original } }, { allowError: true });
      await until(async () => (await t.api.get('/api/admin/config')).data.bookmarks.maxIconKb === original, {
        label: 'bookmarks.maxIconKb restored',
        timeout: 6000,
      }).catch(() => {});
    }
  });

  suite.test('文件库：清理缩略图接口接受 scopes 字段并返回可完成的任务', async (t) => {
    const res = await t.api.post('/api/library/cleanup-thumbnails', { scopes: ['music', 'avatars'] });
    assert(res.status === 202, 'cleanup-thumbnails accepted, got ' + res.status);
    const task = res.data?.task;
    assert(task && task.id, 'cleanup-thumbnails task returned');
    const done = await waitTaskDone(t.api, task.id);
    assert(done.status === 'done', 'thumbnail cleanup task finished: ' + JSON.stringify(done).slice(0, 200));
  });
}
