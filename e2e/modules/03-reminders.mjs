import { gotoDesktop, openApp, sleep, until, assert, uniqueName } from '../lib.mjs';

async function listScope(api, scope) {
  const r = await api.get(`/api/reminders?scope=${scope}&limit=100`);
  return r.data.items || [];
}
async function findPending(api, title) {
  return (await listScope(api, 'pending')).find((x) => x.title === title) || null;
}
async function findAny(api, title) {
  return (await findPending(api, title)) || (await listScope(api, 'done')).find((x) => x.title === title) || null;
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(400);
}

export default function register(suite) {
  suite.test('待办列表加载、未完成/已完成切换与期限筛选', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '待办');
    await win.locator('.reminders-app .todo').first().waitFor({ state: 'visible', timeout: 10000 });
    const pendingTab = win.locator('.tabs .tab').filter({ hasText: '未完成' });
    const doneTab = win.locator('.tabs .tab').filter({ hasText: '已完成' });
    const pendingText = await pendingTab.innerText();
    const doneText = await doneTab.innerText();
    assert(/未完成\s*\d+/.test(pendingText.replace(/\s+/g, ' ')), 'pending tab shows count: ' + pendingText);
    assert(/已完成\s*\d+/.test(doneText.replace(/\s+/g, ' ')), 'done tab shows count: ' + doneText);
    const pendingItems = await listScope(t.api, 'pending');
    const doneItems = await listScope(t.api, 'done');
    assert(pendingItems.length > 0, 'seeded pending reminders exist');
    assert(doneItems.length > 0, 'seeded done reminders exist');
    await doneTab.click();
    await sleep(600);
    const doneRows = win.locator('.todo.done');
    assert((await doneRows.count()) >= 1, 'completed list renders rows');
    await pendingTab.click();
    await sleep(500);
    const groupTabs = win.locator('.group-bar .group-tab');
    const labels = await groupTabs.allInnerTexts();
    assert(labels.some((x) => x.includes('有期限')), 'due filter exists: ' + labels.join('|'));
    await groupTabs.filter({ hasText: '有期限' }).click();
    await sleep(500);
    assert((await win.locator('.todo').count()) > 0, 'due filter shows due reminders');
    await groupTabs.filter({ hasText: '无期限' }).click();
    await sleep(500);
    const plainExpected = pendingItems.filter((x) => !x.dueAt).length;
    const plainRows = await win.locator('.todo').count();
    assert(plainRows === plainExpected || (plainExpected === 0 && plainRows === 0), `no-term filter rows ${plainRows} vs expected ${plainExpected}`);
    if (plainExpected === 0) {
      await win.locator('.cat-empty, .n-empty').first().waitFor({ state: 'visible', timeout: 4000 }).catch(() => {});
    }
    await groupTabs.first().click();
    await closeWin(win);
  });

  suite.test('快速添加待办、置顶、完成、在已完成中恢复', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '待办');
    await win.locator('.reminders-app .todo').first().waitFor({ state: 'visible', timeout: 10000 });
    const title = uniqueName('E2E待办');
    const note = 'E2E备注-' + Date.now();
    const input = win.locator('textarea[placeholder^="添加待办"]');
    await input.fill(`${title}\n${note}`);
    // button can be icon-only under compact layout; locate by title
    await win.locator('.add-btn, button[title="添加待办"]').first().click();
    let item;
    await until(async () => { item = await findAny(t.api, title); return Boolean(item); }, { label: 'reminder created' });
    assert(item.note === note, `note should be saved, got ${JSON.stringify(item.note)}`);
    const row = win.locator(`.todo[data-reminder-id="${item.id}"]`);
    await row.waitFor({ state: 'visible', timeout: 6000 });
    assert((await row.innerText()).includes(title), 'new reminder row visible');
    await row.hover();
    await row.locator('button[title="置顶"]').click();
    await until(async () => { const it = await findAny(t.api, title); return it?.pinned === true; }, { label: 'reminder pinned' });
    await row.locator('button.check').click();
    await until(async () => (await listScope(t.api, 'done')).some((x) => x.id === item.id), { label: 'reminder completed' });
    await row.waitFor({ state: 'detached', timeout: 5000 }).catch(() => {});
    await win.locator('.tabs .tab').filter({ hasText: '已完成' }).click();
    const doneRow = win.locator(`.todo.done[data-reminder-id="${item.id}"]`);
    await doneRow.waitFor({ state: 'visible', timeout: 8000 });
    await doneRow.locator('button[title="更多"]').click();
    const menuItem = page.locator('.n-dropdown-option').filter({ hasText: '恢复为未完成' }).last();
    await menuItem.waitFor({ state: 'visible', timeout: 4000 });
    await menuItem.click();
    await until(async () => { const it = await findPending(t.api, title); return Boolean(it); }, { label: 'reminder restored' });
    await win.locator('.tabs .tab').filter({ hasText: '未完成' }).click();
    await win.locator(`.todo[data-reminder-id="${item.id}"]`).waitFor({ state: 'visible', timeout: 8000 });
    const restoredRow = win.locator(`.todo[data-reminder-id="${item.id}"]`);
    await restoredRow.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^编辑$/ }).last().click();
    const dlg = page.locator('.n-modal').filter({ has: page.locator('.n-dialog__title, .n-card-header', { hasText: '编辑待办' }) }).last();
    await dlg.waitFor({ state: 'visible', timeout: 5000 });
    const newTitle = title + '-改';
    await dlg.locator('input').first().fill(newTitle);
    await dlg.getByRole('button', { name: '保存', exact: true }).click();
    await until(async () => Boolean(await findPending(t.api, newTitle)), { label: 'reminder edited' });
    await restoredRow.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^删除$/ }).last().click();
    const confirm = page.locator('.n-dialog').filter({ hasText: /删除/ }).last();
    if (await confirm.isVisible().catch(() => false)) {
      await confirm.getByRole('button', { name: /删除|确定|确认/ }).last().click();
    }
    await until(async () => !(await findAny(t.api, newTitle)), { label: 'reminder deleted' });
    await closeWin(win);
  });
}
