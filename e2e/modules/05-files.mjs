import fs from 'node:fs';
import path from 'node:path';
import { gotoDesktop, openApp, sleep, until, assert, uniqueName, dialogByTitle, ensureFixtures, FIXTURES } from '../lib.mjs';

async function listDir(api, p) {
  const r = await api.get(`/api/files/list?path=${encodeURIComponent(p)}&page=1&pageSize=100`);
  return r.data.entries || [];
}
async function fileExists(api, p) {
  const r = await api.get(`/api/files/stat?path=${encodeURIComponent(p)}`, { allowError: true });
  return r.status === 200;
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(400);
}
async function confirmDialogButton(page, title, buttonName) {
  const dlg = page.locator('.n-dialog').filter({ hasText: title }).last();
  await dlg.waitFor({ state: 'visible', timeout: 5000 });
  await dlg.getByRole('button', { name: buttonName, exact: true }).click();
}
async function cleanupFolder(api, folderPath) {
  const list = await api.get(`/api/files/list?path=${encodeURIComponent(folderPath)}&page=1&pageSize=100`, { allowError: true });
  if (list.status === 200) {
    for (const e of list.data.entries || []) {
      await api.del('/api/files', { paths: [e.path] }, { allowError: true }).catch(() => {});
    }
  }
  await api.del('/api/files', { paths: [folderPath] }, { allowError: true }).catch(() => {});
  // if direct delete isn't allowed, trash then purge via API
  if (await fileExists(api, folderPath).catch(() => false)) {
    await api.post('/api/files/trash', { paths: [folderPath] }, { allowError: true }).catch(() => {});
  }
}

export default function register(suite) {
  suite.test('文件管理器：新建文件夹/文件、上传、在线编辑保存、重命名', async (t) => {
    const fixtures = ensureFixtures();
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '文件');
    await win.locator('.files-app .browser').waitFor({ state: 'visible', timeout: 10000 });
    const folder = uniqueName('E2E目录');
    const folderPath = '/' + folder;
    const fileName = uniqueName('e2e-edit') + '.txt';
    // create folder in root
    await win.locator('button[aria-label="新建文件夹"]').click();
    const dirDlg = dialogByTitle(page, '新建文件夹');
    await dirDlg.waitFor({ state: 'visible', timeout: 5000 });
    await dirDlg.locator('input[placeholder="名称"]').fill(folder);
    await dirDlg.getByRole('button', { name: '确定', exact: true }).click();
    await until(async () => fileExists(t.api, folderPath), { label: 'folder created on disk' });
    const folderRow = win.locator('.list-row').filter({ hasText: folder }).first();
    await folderRow.waitFor({ state: 'visible', timeout: 6000 });
    await folderRow.click();
    await until(async () => (await win.locator('.crumbs').innerText().catch(() => '')).includes(folder), { label: 'navigated into folder', timeout: 6000 });
    // create text file via toolbar
    await win.locator('button[aria-label="新建文件"]').click();
    const fileDlg = dialogByTitle(page, '新建文件');
    await fileDlg.waitFor({ state: 'visible', timeout: 5000 });
    await fileDlg.locator('input[placeholder="名称"]').fill(fileName);
    await fileDlg.getByRole('button', { name: '确定', exact: true }).click();
    const filePath = `${folderPath}/${fileName}`;
    await until(async () => fileExists(t.api, filePath), { label: 'file created on disk' });
    // upload fixture file through hidden file input
    const uploadInput = win.locator('input[type="file"][multiple]:not([webkitdirectory])');
    await uploadInput.setInputFiles(fixtures.txtPath);
    await until(async () => (await listDir(t.api, folderPath)).some((e) => e.name === 'e2e-upload.txt'), { label: 'upload completed', timeout: 12000 });
    const uploadedRow = win.locator('.list-row').filter({ hasText: 'e2e-upload.txt' }).first();
    await uploadedRow.waitFor({ state: 'visible', timeout: 6000 });
    // open text file and edit in CodeMirror
    const row = win.locator('.list-row').filter({ hasText: fileName }).first();
    await row.click();
    const cm = win.locator('.editor-host .cm-content');
    await cm.waitFor({ state: 'visible', timeout: 8000 });
    await cm.click();
    const marker = 'e2e-saved-marker-' + Date.now();
    await page.keyboard.press('Control+A');
    await page.keyboard.insertText(`line one\n${marker}\n`);
    await sleep(300);
    assert(await win.locator('.save-btn').isEnabled(), 'save button enabled after edit');
    await win.locator('.save-btn').click();
    await until(async () => {
      const txt = await t.api.get(`/api/files/text?path=${encodeURIComponent(filePath)}`);
      return String(txt.data.content || txt.data.text || '').includes(marker);
    }, { label: 'file text saved via API', timeout: 8000 });
    await t.shot('file-editor-saved', page);
    await win.locator('.close-btn').click();
    await win.locator('.browser').waitFor({ state: 'visible', timeout: 6000 });
    // rename uploaded file via row menu
    const upRow = win.locator('.list-row').filter({ hasText: 'e2e-upload.txt' }).first();
    await upRow.locator('button[title="更多操作"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^重命名$/ }).last().click();
    const renameDlg = dialogByTitle(page, '重命名');
    await renameDlg.waitFor({ state: 'visible', timeout: 5000 });
    const renamed = 'e2e-renamed-' + Date.now() + '.txt';
    await renameDlg.locator('input[placeholder="名称"]').fill(renamed);
    await renameDlg.getByRole('button', { name: '确定', exact: true }).click();
    await until(async () => fileExists(t.api, `${folderPath}/${renamed}`), { label: 'renamed file exists' });
    assert(!(await fileExists(t.api, `${folderPath}/e2e-upload.txt`)), 'old upload name gone after rename');
    await cleanupFolder(t.api, folderPath);
    await closeWin(win);
  });

  suite.test('文件移入回收站并在回收站恢复，目录清理', async (t) => {
    const fixtures = ensureFixtures();
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '文件');
    await win.locator('.files-app .browser').waitFor({ state: 'visible', timeout: 10000 });
    const folder = uniqueName('E2E回收');
    const folderPath = '/' + folder;
    await win.locator('button[aria-label="新建文件夹"]').click();
    const dirDlg = dialogByTitle(page, '新建文件夹');
    await dirDlg.waitFor({ state: 'visible', timeout: 5000 });
    await dirDlg.locator('input[placeholder="名称"]').fill(folder);
    await dirDlg.getByRole('button', { name: '确定', exact: true }).click();
    await until(async () => fileExists(t.api, folderPath), { label: 'folder created' });
    const folderRow = win.locator('.list-row').filter({ hasText: folder }).first();
    await folderRow.waitFor({ state: 'visible', timeout: 6000 });
    await folderRow.click();
    await until(async () => (await win.locator('.crumbs').innerText().catch(() => '')).includes(folder), { label: 'inside folder', timeout: 6000 });
    // upload then trash uploaded file via row menu
    const uploadInput = win.locator('input[type="file"][multiple]:not([webkitdirectory])');
    await uploadInput.setInputFiles(fixtures.txtPath);
    await until(async () => (await listDir(t.api, folderPath)).some((e) => e.name === 'e2e-upload.txt'), { label: 'upload completed', timeout: 12000 });
    const row = win.locator('.list-row').filter({ hasText: 'e2e-upload.txt' }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.locator('button[title="更多操作"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^删除$/ }).last().click();
    await confirmDialogButton(page, '删除项目', '移入回收站');
    await until(async () => {
      const tr = await t.api.get('/api/files/trash?page=1&pageSize=100');
      return (tr.data.items || []).some((i) => i.name === 'e2e-upload.txt' && i.originalPath === `${folderPath}/e2e-upload.txt`);
    }, { label: 'file in trash', timeout: 10000 });
    // open trash view from directory tree footer
    await win.locator('.tree-foot .foot-btn').filter({ hasText: '回收站' }).click();
    const trashRow = win.locator('.trash .list-row').filter({ hasText: 'e2e-upload.txt' }).filter({ hasText: folder }).first();
    await trashRow.waitFor({ state: 'visible', timeout: 8000 });
    await trashRow.locator('input[type="checkbox"]').click();
    const restoreBtn = win.locator('.selection-bar .n-button').filter({ hasText: '恢复' }).first();
    await restoreBtn.waitFor({ state: 'visible', timeout: 5000 });
    await restoreBtn.click();
    const restoreDlg = page.locator('.n-dialog').filter({ hasText: '批量恢复' }).last();
    await restoreDlg.waitFor({ state: 'visible', timeout: 5000 });
    await restoreDlg.getByRole('button', { name: '恢复', exact: true }).click();
    await until(async () => fileExists(t.api, `${folderPath}/e2e-upload.txt`), { label: 'file restored to original path', timeout: 10000 });
    const afterTrash = await t.api.get('/api/files/trash?page=1&pageSize=100');
    assert(!(afterTrash.data.items || []).some((i) => i.originalPath === `${folderPath}/e2e-upload.txt`), 'restored item left trash');
    await t.shot('file-restored', page);
    await cleanupFolder(t.api, folderPath);
    await closeWin(win);
  });
}
