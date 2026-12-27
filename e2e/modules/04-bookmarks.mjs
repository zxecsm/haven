import { gotoDesktop, openApp, sleep, until, assert, uniqueName, dialogByTitle, BASE } from '../lib.mjs';

async function listBookmarks(api, query = '') {
  const r = await api.get(`/api/bookmarks/list?limit=100${query ? '&q=' + encodeURIComponent(query) : ''}`);
  return r.data.items || [];
}
async function listTrash(api, query = '') {
  const r = await api.get(`/api/bookmarks/trash?limit=100&page=1${query ? '&q=' + encodeURIComponent(query) : ''}`);
  return r.data.items || [];
}
async function findBookmark(api, title) {
  return (await listBookmarks(api, title)).find((b) => b.title === title) || null;
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(400);
}
async function confirmDanger(page, positiveText) {
  const dlg = page.locator('.n-dialog').filter({ hasText: positiveText }).last();
  await dlg.waitFor({ state: 'visible', timeout: 5000 });
  await dlg.getByRole('button', { name: positiveText, exact: true }).click();
  await sleep(300);
}

export default function register(suite) {
  suite.test('书签应用加载分组、卡片、搜索和回收站视图', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '书签');
    await win.locator('.card-list .card').first().waitFor({ state: 'visible', timeout: 10000 });
    const totalText = await win.locator('.content-head').innerText();
    assert(/\d+ 个书签/.test(totalText), 'header shows bookmark total: ' + totalText);
    // sidebar groups
    const specials = await win.locator('.group-tree .special .special-name').allInnerTexts();
    assert(specials.some((x) => x.includes('全部书签')), 'all bookmarks entry: ' + specials.join('|'));
    assert(specials.some((x) => x.includes('未分类')), 'ungrouped entry');
    const groupRow = win.locator('.group-tree .group-node .row').filter({ hasText: '测试数据分组 001' }).first();
    await groupRow.waitFor({ state: 'visible', timeout: 6000 });
    await groupRow.click();
    await sleep(500);
    assert((await groupRow.getAttribute('class')).includes('active'), 'group selected');
    const cards = await win.locator('.card-list .card').count();
    assert(cards > 0, 'group shows bookmarks');
    // search
    const search = win.locator('input[placeholder="搜索标题、网址、标签…"]');
    await search.fill('测试数据书签 001');
    await search.press('Enter');
    await until(async () => (await win.locator('.card-list .card').count()) === 1, { label: 'search narrows to 1 card', timeout: 6000 });
    assert((await win.locator('.card-list .card').first().innerText()).includes('测试数据书签 001'), 'search result title');
    assert((await win.locator('.content-head').innerText()).includes('搜索'), 'header shows search mode');
    await search.fill('');
    await search.press('Enter');
    await sleep(500);
    // trash view
    await win.locator('.side-foot .foot-btn').click();
    await sleep(600);
    assert((await win.locator('.side-foot .foot-btn').getAttribute('class')).includes('is-active'), 'trash active');
    const trashCards = await win.locator('.card-list .card').count();
    assert(trashCards > 0, 'trash has seeded deleted bookmarks');
    assert((await win.locator('.content-head').innerText()).includes('已删除'), 'trash heading');
    await win.locator('.group-tree .special').filter({ hasText: '全部书签' }).click();
    await sleep(400);
    await t.shot('bookmarks-main', page);
    await closeWin(win);
  });

  suite.test('新建分组与书签、编辑、导出、移入回收站并恢复', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '书签');
    await win.locator('.card-list .card').first().waitFor({ state: 'visible', timeout: 10000 });
    const groupName = uniqueName('E2E分组');
    const title = uniqueName('E2E书签');
    const url = 'https://example.com/e2e-' + Date.now();
    // create group
    await win.locator('button[aria-label="新建分组"]').click();
    const groupDlg = dialogByTitle(page, '新建分组');
    await groupDlg.waitFor({ state: 'visible', timeout: 5000 });
    await page.locator('input[placeholder="分组名称"]').fill(groupName);
    await groupDlg.getByRole('button', { name: '创建', exact: true }).click();
    await until(async () => {
      const tree = await t.api.get('/api/bookmarks/tree');
      return (tree.data.groups || []).some((g) => g.name === groupName);
    }, { label: 'group created' });
    await sleep(500);
    const groupRow = win.locator('.group-tree .group-node .row').filter({ hasText: groupName }).first();
    await groupRow.waitFor({ state: 'visible', timeout: 5000 });
    assert((await groupRow.getAttribute('class')).includes('active'), 'new group auto-selected');
    // add bookmark inside group
    await win.locator('button[aria-label="添加书签"]').click();
    const bmDlg = dialogByTitle(page, '添加书签');
    await bmDlg.waitFor({ state: 'visible', timeout: 5000 });
    await bmDlg.locator('input[placeholder="https://example.com"]').fill(url);
    await bmDlg.locator('input[placeholder="留空则使用域名"]').fill(title);
    await bmDlg.locator('textarea[placeholder="可选"]').fill('E2E 描述内容');
    await bmDlg.locator('input[placeholder="用逗号分隔"]').fill('e2e,标签A');
    await bmDlg.getByRole('button', { name: '添加', exact: true }).click();
    let bookmark;
    await until(async () => { bookmark = await findBookmark(t.api, title); return Boolean(bookmark); }, { label: 'bookmark created via API', timeout: 10000 });
    assert(bookmark.url === url, 'url saved');
    assert(bookmark.description === 'E2E 描述内容', 'description saved');
    assert(bookmark.tags.includes('e2e') && bookmark.tags.includes('标签A'), 'tags saved: ' + JSON.stringify(bookmark.tags));
    const tree = await t.api.get('/api/bookmarks/tree');
    const group = tree.data.groups.find((g) => g.name === groupName);
    assert(bookmark.groupId === group.id, 'bookmark in selected group');
    const card = win.locator('.card-list .card').filter({ hasText: title }).first();
    await card.waitFor({ state: 'visible', timeout: 6000 });
    assert((await card.innerText()).includes('example.com'), 'card shows host');
    // edit bookmark
    await card.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^编辑$/ }).last().click();
    const editDlg = dialogByTitle(page, '编辑书签');
    await editDlg.waitFor({ state: 'visible', timeout: 5000 });
    const newTitle = title + '-改';
    await editDlg.locator('input[placeholder="留空则使用域名"]').fill(newTitle);
    await editDlg.getByRole('button', { name: '保存', exact: true }).click();
    await until(async () => Boolean(await findBookmark(t.api, newTitle)), { label: 'bookmark edited' });
    // search finds edited bookmark
    const search = win.locator('input[placeholder="搜索标题、网址、标签…"]');
    await search.fill(newTitle);
    await search.press('Enter');
    await until(async () => (await win.locator('.card-list .card').count()) === 1, { label: 'search edited bookmark', timeout: 6000 });
    assert((await win.locator('.card-list .card').first().innerText()).includes(newTitle), 'edited title shown');
    // export HTML download
    const [download] = await Promise.all([
      page.waitForEvent('download', { timeout: 10000 }).catch(() => null),
      win.locator('button[aria-label="导出书签"]').click(),
    ]);
    assert(download, 'export triggers a download');
    await search.fill('');
    await search.press('Enter');
    await sleep(500);
    // select group again and trash bookmark via card menu
    await groupRow.click();
    await sleep(500);
    const editedCard = win.locator('.card-list .card').filter({ hasText: newTitle }).first();
    await editedCard.waitFor({ state: 'visible', timeout: 6000 });
    await editedCard.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '移入回收站' }).last().click();
    const delDlg = dialogByTitle(page, '移入回收站');
    await delDlg.waitFor({ state: 'visible', timeout: 5000 });
    await delDlg.getByRole('button', { name: '移入回收站', exact: true }).click();
    await until(async () => (await listTrash(t.api, newTitle)).some((b) => b.id === bookmark.id), { label: 'bookmark moved to trash' });
    // trash view restore
    await win.locator('.side-foot .foot-btn').click();
    await sleep(500);
    const trashCard = win.locator('.card-list .card').filter({ hasText: newTitle }).first();
    await trashCard.waitFor({ state: 'visible', timeout: 6000 });
    await trashCard.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: /^恢复$/ }).last().click();
    const restoreDlg = dialogByTitle(page, '恢复书签');
    await restoreDlg.waitFor({ state: 'visible', timeout: 5000 });
    await restoreDlg.getByRole('button', { name: '恢复', exact: true }).click();
    await until(async () => Boolean(await findBookmark(t.api, newTitle)), { label: 'bookmark restored', timeout: 8000 });
    // delete again then purge
    await win.locator('.group-tree .special').filter({ hasText: '全部书签' }).click();
    await sleep(500);
    const againCard = win.locator('.card-list .card').filter({ hasText: newTitle }).first();
    await againCard.waitFor({ state: 'visible', timeout: 6000 });
    await againCard.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '移入回收站' }).last().click();
    await delDlg.waitFor({ state: 'visible', timeout: 5000 });
    await delDlg.getByRole('button', { name: '移入回收站', exact: true }).click();
    await until(async () => (await listTrash(t.api, newTitle)).some((b) => b.id === bookmark.id), { label: 'bookmark trashed again' });
    await win.locator('.side-foot .foot-btn').click();
    await sleep(500);
    const cardInTrash = win.locator('.card-list .card').filter({ hasText: newTitle }).first();
    await cardInTrash.waitFor({ state: 'visible', timeout: 6000 });
    await cardInTrash.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '彻底删除' }).last().click();
    await confirmDanger(page, '彻底删除');
    await until(async () => !(await listTrash(t.api, newTitle)).some((b) => b.id === bookmark.id), { label: 'bookmark purged' });
    await t.shot('bookmark-purged', page);
    // cleanup group through UI
    await win.locator('.group-tree .special').filter({ hasText: '全部书签' }).click();
    await sleep(400);
    await groupRow.hover();
    await groupRow.locator('button[title="更多"]').click();
    await page.locator('.n-dropdown-option').filter({ hasText: '删除分组' }).last().click();
    const delGroup = page.locator('.n-dialog').filter({ hasText: '删除分组' }).last();
    await delGroup.waitFor({ state: 'visible', timeout: 5000 });
    await delGroup.getByRole('button', { name: '删除', exact: true }).click();
    await until(async () => {
      const tr = await t.api.get('/api/bookmarks/tree');
      return !(tr.data.groups || []).some((g) => g.id === group.id);
    }, { label: 'group deleted' });
    await closeWin(win);
  });
}
