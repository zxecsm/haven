import fs from 'node:fs';
import path from 'node:path';
import { gotoDesktop, openApp, sleep, until, assert, uniqueName, dialogByTitle, ensureFixtures, FIXTURES, makePng } from '../lib.mjs';

async function listImages(api) {
  const r = await api.get('/api/images?page=1&pageSize=100');
  return r.data.items || [];
}
async function listTrash(api) {
  const r = await api.get('/api/images/trash?page=1&pageSize=100');
  return r.data.items || [];
}
async function findImage(api, title) {
  return (await listImages(api)).find((i) => i.title === title) || null;
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(400);
}
function uniquePng(tag) {
  const p = path.join(FIXTURES, `${tag}.png`);
  const seed = Date.now() % 16777215;
  fs.writeFileSync(p, makePng(140, 92, [seed & 0xff, (seed >> 8) & 0xff, (seed >> 16) & 0xff, 255]));
  return p;
}

export default function register(suite) {
  suite.test('图床：加载图片网格、查看原图预览与回收站', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '图床');
    await win.locator('.images-app .image-grid .card').first().waitFor({ state: 'visible', timeout: 10000 });
    const cards = win.locator('.images-app .image-grid .card');
    assert((await cards.count()) >= 3, 'seeded image cards visible');
    const firstText = await cards.first().innerText();
    assert(firstText.includes('测试数据图片 001'), 'first image title: ' + firstText);
    assert((await win.locator('.images-app .foot-count').innerText()).includes('共 3 张'), 'footer total');
    // preview viewer
    await cards.first().click();
    const viewer = page.locator('.viewer');
    await viewer.waitFor({ state: 'visible', timeout: 5000 });
    assert((await viewer.innerText()).includes('测试数据图片 001'), 'viewer title shown');
    await viewer.locator('.viewer-head .close').click();
    await viewer.waitFor({ state: 'hidden', timeout: 5000 });
    // trash dialog with seeded item and preview
    await win.locator('.images-app .foot-btn').click();
    const td = dialogByTitle(page, '图床回收站');
    await td.waitFor({ state: 'visible', timeout: 5000 });
    const row = td.locator('.trash-row').filter({ hasText: '测试数据图片 004' }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.locator('.trash-thumb').click();
    await page.locator('.viewer').waitFor({ state: 'visible', timeout: 5000 });
    assert((await page.locator('.viewer').innerText()).includes('测试数据图片 004'), 'trash preview shows seed image');
    await page.locator('.viewer-head .close').click();
    await page.locator('.viewer').waitFor({ state: 'hidden', timeout: 5000 });
    await t.shot('images-trash', page);
    await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await td.waitFor({ state: 'hidden', timeout: 5000 });
    await closeWin(win);
  });

  suite.test('图床：上传、结果信息、删除到回收站、恢复与彻底删除', async (t) => {
    ensureFixtures();
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '图床');
    await win.locator('.images-app .image-grid .card').first().waitFor({ state: 'visible', timeout: 10000 });
    const title = uniqueName('E2E图');
    const png = uniquePng(title);
    await win.locator('.images-app input[type="file"]').setInputFiles(png);
    let img;
    await until(async () => { img = await findImage(t.api, title); return Boolean(img); }, { label: 'image uploaded', timeout: 12000 });
    const resultDlg = dialogByTitle(page, '上传完成');
    await resultDlg.waitFor({ state: 'visible', timeout: 6000 });
    const resultText = await resultDlg.innerText();
    assert(resultText.includes(title), 'result dialog title');
    assert(resultText.includes(`/i/${img.id}`), 'result dialog has public url');
    assert(resultText.includes(`![${title}]`), 'result dialog has markdown');
    assert(resultText.includes('<img src='), 'result dialog has html');
    assert(resultText.includes('140 × 92') || resultText.includes('140×92'), 'result shows dimensions: ' + resultText.slice(0, 200));
    await t.shot('images-upload-result', page);
    await resultDlg.locator('.result-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await resultDlg.waitFor({ state: 'hidden', timeout: 5000 });
    const card = win.locator('.images-app .card').filter({ hasText: title }).first();
    await card.waitFor({ state: 'visible', timeout: 8000 });
    // delete via card menu
    await card.hover();
    await card.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^删除$/ }).last().click();
    const delDlg = page.locator('.n-dialog').filter({ hasText: '删除图片' }).last();
    await delDlg.getByRole('button', { name: '删除', exact: true }).click();
    await until(async () => (await listTrash(t.api)).some((i) => i.id === img.id), { label: 'image moved to trash', timeout: 8000 });
    // open trash, restore
    await win.locator('.images-app .foot-btn').click();
    let td = dialogByTitle(page, '图床回收站');
    await td.waitFor({ state: 'visible', timeout: 5000 });
    let row = td.locator('.trash-row').filter({ hasText: title }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.click();
    await td.locator('.selection-bar .n-button').filter({ hasText: '恢复' }).click();
    await until(async () => Boolean(await findImage(t.api, title)), { label: 'image restored', timeout: 8000 });
    await until(async () => !(await td.locator('.trash-row').filter({ hasText: title }).count()), { label: 'trash row removed', timeout: 6000 });
    await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await td.waitFor({ state: 'hidden', timeout: 5000 });
    await card.waitFor({ state: 'visible', timeout: 6000 });
    // enter multi-select mode, select card, batch delete
    await win.locator('.images-app .topbar button[aria-label="多选"]').click();
    await card.locator('.selection-check').click();
    await win.locator('.selection-bar').getByRole('button', { name: '删除', exact: true }).click();
    const batchDlg = page.locator('.n-dialog').filter({ hasText: '批量删除图片' }).last();
    await batchDlg.getByRole('button', { name: '删除', exact: true }).click();
    await until(async () => (await listTrash(t.api)).some((i) => i.id === img.id), { label: 'image batch trashed', timeout: 8000 });
    await win.locator('.selection-bar .selection-clear').click().catch(() => {});
    // purge
    await win.locator('.images-app .foot-btn').click();
    td = dialogByTitle(page, '图床回收站');
    await td.waitFor({ state: 'visible', timeout: 5000 });
    row = td.locator('.trash-row').filter({ hasText: title }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.click();
    await td.locator('.selection-bar .n-button').filter({ hasText: '彻底删除' }).click();
    const purgeDlg = page.locator('.n-dialog').filter({ hasText: '彻底删除' }).last();
    await purgeDlg.getByRole('button', { name: '彻底删除', exact: true }).click();
    await until(async () => !(await listTrash(t.api)).some((i) => i.id === img.id), { label: 'image purged', timeout: 8000 });
    assert(!(await findImage(t.api, title)), 'purged image absent from library');
    await t.shot('images-purged', page);
    await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await td.waitFor({ state: 'hidden', timeout: 5000 });
    await closeWin(win);
  });
}
