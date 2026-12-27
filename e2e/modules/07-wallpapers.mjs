import fs from 'node:fs';
import path from 'node:path';
import { gotoDesktop, openApp, sleep, until, assert, uniqueName, dialogByTitle, ensureFixtures, FIXTURES, makePng } from '../lib.mjs';

async function listMine(api, type = 'desktop') {
  const r = await api.get(`/api/wallpapers?scope=mine&type=${type}&page=1&pageSize=100`);
  return r.data.items || [];
}
async function listFavorites(api, type = 'desktop') {
  const r = await api.get(`/api/wallpapers?scope=favorites&type=${type}&page=1&pageSize=100`);
  return r.data.items || [];
}
async function listTrash(api) {
  const r = await api.get('/api/wallpapers/trash?page=1&pageSize=100');
  return r.data.items || [];
}
async function getSlots(api) {
  const r = await api.get('/api/wallpapers/slots');
  return r.data;
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(400);
}
function uniquePng(tag) {
  const p = path.join(FIXTURES, `${tag}.png`);
  const seed = Date.now() % 16777215;
  fs.writeFileSync(p, makePng(160, 100, [(seed >> 8) & 0xff, seed & 0xff, (seed >> 16) & 0xff, 255]));
  return p;
}

export default function register(suite) {
  suite.test('壁纸：列表分类与范围切换、收藏空态、历史与回收站', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '壁纸');
    await win.locator('.wallpapers-app .wallpaper-grid .card').first().waitFor({ state: 'visible', timeout: 10000 });
    const cards = win.locator('.wallpapers-app .wallpaper-grid .card');
    const cardTitles = await cards.allInnerTexts();
    assert(cardTitles.some((x) => x.includes('测试数据壁纸 001')), 'mine desktop shows seed 001: ' + cardTitles.join('|'));
    assert(cardTitles.some((x) => x.includes('测试数据壁纸 003')), 'mine desktop includes own public seed 003');
    const card001 = cards.filter({ hasText: '测试数据壁纸 001' }).first();
    assert((await card001.getAttribute('class')).includes('applied'), 'slot wallpaper marked applied');
    // mobile type
    await win.locator('.wallpapers-app .tabs button').filter({ hasText: '手机' }).click();
    await until(async () => (await cards.first().innerText().catch(() => '')).includes('测试数据壁纸 002'), { label: 'mobile tab shows seed 002', timeout: 8000 });
    await win.locator('.wallpapers-app .tabs button').filter({ hasText: '桌面' }).click();
    await until(async () => (await cards.first().innerText().catch(() => '')).includes('测试数据壁纸 001'), { label: 'desktop tab back', timeout: 8000 });
    // public scope
    await win.locator('.wallpapers-app .scope-bar .scope-tab').filter({ hasText: /^公开$/ }).click();
    await until(async () => (await cards.first().innerText().catch(() => '')).includes('测试数据壁纸 003'), { label: 'public scope shows seed 003', timeout: 8000 });
    // favorites empty
    await win.locator('.wallpapers-app .scope-bar .scope-tab').filter({ hasText: /^收藏$/ }).click();
    await sleep(700);
    assert((await win.locator('.wallpapers-app .wallpaper-grid .card').count()) === 0, 'favorites empty');
    assert((await win.locator('.wallpapers-app').innerText()).includes('收藏') || (await win.locator('.wallpapers-app .empty').count()) > 0, 'favorites empty view rendered');
    // history empty on fresh context
    await win.locator('.wallpapers-app .scope-bar .scope-tab').filter({ hasText: /^历史$/ }).click();
    await sleep(500);
    assert((await win.locator('.wallpapers-app .history-view').innerText()).includes('还没有切换记录'), 'history empty view');
    // trash dialog
    await win.locator('.wallpapers-app .foot-btn').click();
    const td = dialogByTitle(page, '壁纸回收站');
    await td.waitFor({ state: 'visible', timeout: 5000 });
    const row = td.locator('.trash-row').filter({ hasText: '测试数据壁纸 004' }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    assert((await row.innerText()).includes('128×96') || (await row.innerText()).includes('128 × 96'), 'trash row subtitle: ' + (await row.innerText()));
    await t.shot('wallpapers-trash', page);
    await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await td.waitFor({ state: 'hidden', timeout: 5000 });
    await closeWin(win);
  });

  suite.test('壁纸：上传、编辑标题、收藏、应用、删除、恢复与彻底删除', async (t) => {
    ensureFixtures();
    const originalSlots = await getSlots(t.api);
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '壁纸');
    const cards = win.locator('.wallpapers-app .wallpaper-grid .card');
    await cards.first().waitFor({ state: 'visible', timeout: 10000 });
    const title = uniqueName('E2E壁纸');
    const png = uniquePng(title);
    await win.locator('.wallpapers-app button[aria-label="上传壁纸"]').click();
    const upDlg = dialogByTitle(page, '上传壁纸');
    await upDlg.waitFor({ state: 'visible', timeout: 5000 });
    await win.locator('.wallpapers-app input[type="file"]').setInputFiles(png);
    await until(async () => (await upDlg.locator('.upload-file-summary').innerText().catch(() => '')).includes(`${title}.png`), { label: 'upload file summary', timeout: 6000 });
    const startBtn = upDlg.getByRole('button', { name: '开始上传', exact: true });
    assert(!(await startBtn.isDisabled()), 'start upload enabled after choosing file');
    await startBtn.click();
    await upDlg.waitFor({ state: 'hidden', timeout: 5000 });
    let item;
    await until(async () => { item = (await listMine(t.api)).find((w) => w.title === title); return Boolean(item); }, { label: 'wallpaper uploaded', timeout: 12000 });
    const card = cards.filter({ hasText: title }).first();
    await card.waitFor({ state: 'visible', timeout: 8000 });
    assert((await card.innerText()).includes('私密'), 'uploaded wallpaper private badge');
    // edit title via menu
    await card.hover();
    await card.locator('button[aria-label="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '编辑壁纸' }).last().click();
    const editDlg = dialogByTitle(page, '编辑壁纸');
    await editDlg.waitFor({ state: 'visible', timeout: 5000 });
    const newTitle = title + '-改';
    await editDlg.locator('input').first().fill(newTitle);
    await editDlg.getByRole('button', { name: '保存', exact: true }).click();
    await editDlg.waitFor({ state: 'hidden', timeout: 6000 });
    await until(async () => (await listMine(t.api)).some((w) => w.id === item.id && w.title === newTitle), { label: 'wallpaper title updated', timeout: 8000 });
    const editedCard = cards.filter({ hasText: newTitle }).first();
    await editedCard.waitFor({ state: 'visible', timeout: 6000 });
    // favorite then unfavorite via menu
    await editedCard.hover();
    await editedCard.locator('button[aria-label="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^收藏$/ }).last().click();
    await until(async () => (await listFavorites(t.api)).some((w) => w.id === item.id), { label: 'wallpaper favorited', timeout: 8000 });
    await editedCard.hover();
    await editedCard.locator('button[aria-label="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '取消收藏' }).last().click();
    await until(async () => !(await listFavorites(t.api)).some((w) => w.id === item.id), { label: 'wallpaper unfavorited', timeout: 8000 });
    // apply wallpaper via card action
    await editedCard.hover();
    await editedCard.locator('button[aria-label="应用壁纸"]').click();
    await until(async () => (await getSlots(t.api)).desktop?.id === item.id, { label: 'wallpaper applied to desktop slot', timeout: 8000 });
    await editedCard.waitFor({ state: 'visible', timeout: 4000 });
    assert((await editedCard.getAttribute('class')).includes('applied'), 'edited card marked applied');
    await t.shot('wallpaper-applied', page);
    // delete to trash
    await editedCard.hover();
    await editedCard.locator('button[aria-label="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '删除壁纸' }).last().click();
    const delDlg = page.locator('.n-dialog').filter({ hasText: '删除壁纸' }).last();
    await delDlg.getByRole('button', { name: '删除', exact: true }).click();
    await until(async () => (await listTrash(t.api)).some((w) => w.id === item.id), { label: 'wallpaper moved to trash', timeout: 8000 });
    // restore from trash dialog
    await win.locator('.wallpapers-app .foot-btn').click();
    let td = dialogByTitle(page, '壁纸回收站');
    await td.waitFor({ state: 'visible', timeout: 5000 });
    let row = td.locator('.trash-row').filter({ hasText: newTitle }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.click();
    await td.locator('.selection-bar .n-button').filter({ hasText: '恢复' }).click();
    await until(async () => (await listMine(t.api)).some((w) => w.id === item.id), { label: 'wallpaper restored', timeout: 8000 });
    await until(async () => (await td.locator('.trash-row').filter({ hasText: newTitle }).count()) === 0, { label: 'restored row removed from trash dialog', timeout: 6000 });
    await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await td.waitFor({ state: 'hidden', timeout: 5000 });
    // delete again then purge
    await editedCard.waitFor({ state: 'visible', timeout: 6000 });
    await editedCard.hover();
    await editedCard.locator('button[aria-label="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '删除壁纸' }).last().click();
    await delDlg.waitFor({ state: 'visible', timeout: 5000 });
    await delDlg.getByRole('button', { name: '删除', exact: true }).click();
    await until(async () => (await listTrash(t.api)).some((w) => w.id === item.id), { label: 'wallpaper trashed again', timeout: 8000 });
    await win.locator('.wallpapers-app .foot-btn').click();
    td = dialogByTitle(page, '壁纸回收站');
    await td.waitFor({ state: 'visible', timeout: 5000 });
    row = td.locator('.trash-row').filter({ hasText: newTitle }).first();
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.click();
    await td.locator('.selection-bar .n-button').filter({ hasText: '彻底删除' }).click();
    const purgeDlg = page.locator('.n-dialog').filter({ hasText: '彻底删除' }).last();
    await purgeDlg.getByRole('button', { name: '彻底删除', exact: true }).click();
    await until(async () => !(await listTrash(t.api)).some((w) => w.id === item.id), { label: 'wallpaper purged', timeout: 8000 });
    assert(!(await listMine(t.api)).some((w) => w.id === item.id), 'purged wallpaper absent from library');
    await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
    await td.waitFor({ state: 'hidden', timeout: 5000 });
    // restore original desktop slot
    if (originalSlots.desktop?.id) {
      await t.api.put('/api/wallpapers/slots/desktop', { wallpaperId: originalSlots.desktop.id });
    } else {
      await t.api.put('/api/wallpapers/slots/desktop', { wallpaperId: null });
    }
    await closeWin(win);
  });
}
