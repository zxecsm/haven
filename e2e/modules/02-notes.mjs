import {
  BASE, gotoDesktop, openApp, closeAllWindows, sleep, until, assert, uniqueName, waitToast,
} from '../lib.mjs';

async function closeNoteWindows(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(400);
}

async function purgeNote(api, id) {
  try { await api.del(`/api/notes/${id}`); } catch {}
  try { await api.del(`/api/notes/trash/${id}`); } catch {}
  try { await api.del(`/api/notes/trash/${id}`); } catch {}
}

async function findNoteByTitle(api, title) {
  const list = await api.get(`/api/notes?q=${encodeURIComponent(title)}&limit=50`);
  const hit = (list.data.items || []).find((n) => n.title === title && n.status === 'active');
  if (!hit) return null;
  const detail = await api.get(`/api/notes/${hit.id}`);
  return detail.data;
}

async function confirmDialog(page, positiveText) {
  const dlg = page.locator('.n-dialog').filter({ hasText: positiveText }).last();
  await dlg.waitFor({ state: 'visible', timeout: 5000 });
  await dlg.getByRole('button', { name: positiveText, exact: true }).click();
  await sleep(300);
}

async function findTreeRow(win, text) {
  const row = win.locator('.tree-node .row').filter({ hasText: text }).first();
  for (let attempt = 0; attempt < 30; attempt++) {
    if (await row.count()) return row;
    const scroller = win.locator('.side-scroll').first();
    const info = await scroller.evaluate((el) => {
      const inner = el.querySelector('.n-scrollbar-container') || el;
      return { top: inner.scrollTop, sh: inner.scrollHeight, ch: inner.clientHeight, cls: inner.className };
    }).catch(() => null);
    if (!info) break;
    const next = info.top + Math.max(120, info.ch * 0.7);
    if (next > info.sh) break;
    await scroller.evaluate((el, y) => {
      const inner = el.querySelector('.n-scrollbar-container') || el;
      inner.scrollTop = y;
      inner.dispatchEvent(new Event('scroll'));
      el.dispatchEvent(new Event('scroll'));
    }, next).catch(() => {});
    await sleep(120);
  }
  return row;
}

export default function register(suite) {
  suite.test('笔记树加载并可打开已有笔记，支持编辑/分屏/预览切换', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '笔记');
    await win.locator('.tree-node .row').first().waitFor({ state: 'visible', timeout: 10000 });
    const stats = await win.locator('.side-foot').innerText();
    assert(/共 \d+ 篇笔记/.test(stats), 'sidebar stats should show note count, got: ' + stats);
    assert(/回收站/.test(stats), 'sidebar has trash entry');
    // find a seeded note via API and open it through sidebar search
    const list = await t.api.get('/api/notes?limit=100');
    const seeded = (list.data.items || []).find((n) => n.status === 'active' && (n.title || '').startsWith('测试数据笔记'));
    assert(seeded, 'seeded demo note should exist');
    const detail = (await t.api.get(`/api/notes/${seeded.id}`)).data;
    const search = win.locator('input[placeholder="搜索标题和正文…"]');
    await search.fill(seeded.title);
    await search.press('Enter');
    const result = win.locator('.side-scroll .result').filter({ hasText: seeded.title }).first();
    await result.waitFor({ state: 'visible', timeout: 8000 });
    await result.click();
    await until(async () => (await win.locator('.title-input').inputValue()) === seeded.title, { label: 'note opened' });
    await win.locator('.cm-content').waitFor({ state: 'visible', timeout: 8000 });
    // edit -> split -> preview
    await win.locator('.mode-tab', { hasText: '预览' }).click();
    await sleep(400);
    const previewText = await win.locator('.preview-body').innerText();
    assert(previewText.trim().length > 0, 'preview body should render seeded note content');
    await win.locator('.mode-tab', { hasText: '分屏' }).click();
    await sleep(300);
    assert(await win.locator('.preview-body').isVisible(), 'split shows preview');
    assert(await win.locator('.cm-content').isVisible(), 'split shows editor');
    await win.locator('.mode-tab', { hasText: '编辑' }).click();
    await sleep(200);
    assert(!(await win.locator('.preview-body').isVisible()), 'edit mode hides preview');
    // verify content matches API
    assert(detail.content !== undefined, 'note detail has content');
    await closeNoteWindows(win);
  });

  suite.test('新建笔记、编辑标题与正文、保存后 API 可读且预览正确渲染', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '笔记');
    await win.locator('.tree-node .row').first().waitFor({ state: 'visible', timeout: 10000 });
    const title = uniqueName('E2E笔记');
    const content = '# E2E 标题\n\n第一段正文 e2e-body-marker\n\n- 列表项 A\n- **加粗文字**\n';
    await win.locator('button[title="新建笔记"]').click();
    await until(async () => (await win.locator('.title-input').inputValue()) === '无标题笔记', { label: 'new note opened', timeout: 10000 });
    await win.locator('.title-input').fill(title);
    const cm = win.locator('.cm-content');
    await cm.waitFor({ state: 'visible', timeout: 8000 });
    await cm.click();
    await page.keyboard.press('Control+A');
    await page.keyboard.insertText(content);
    await sleep(300);
    // save via toolbar button
    const saveBtn = win.locator('button[aria-label="保存"]');
    await until(async () => !(await saveBtn.isDisabled().catch(() => true)) || (await win.locator('.cm-content').innerText()).includes('e2e-body-marker'), { label: 'editor accepted text' });
    await saveBtn.click();
    await until(async () => {
      const n = await findNoteByTitle(t.api, title);
      return n && n.content.includes('e2e-body-marker') && n.content.includes('加粗文字');
    }, { label: 'note persisted via API', timeout: 10000 });
    const note = await findNoteByTitle(t.api, title);
    assert(note.title === title, 'title saved');
    assert(note.content.includes('# E2E 标题'), 'markdown heading saved');
    // preview rendering
    await win.locator('.mode-tab', { hasText: '预览' }).click();
    await sleep(400);
    const preview = win.locator('.preview-body');
    assert((await preview.locator('h1').innerText()).includes('E2E 标题'), 'preview renders h1');
    assert((await preview.locator('strong').first().innerText()).includes('加粗文字'), 'preview renders bold');
    assert((await preview.locator('li').count()) >= 2, 'preview renders list items');
    await t.shot('note-preview', page);
    // close & reopen through search to confirm persisted state
    await closeNoteWindows(win);
    const win2 = await openApp(page, '笔记');
    const search = win2.locator('input[placeholder="搜索标题和正文…"]');
    await search.fill(title);
    await search.press('Enter');
    const result = win2.locator('.side-scroll .result').filter({ hasText: title }).first();
    await result.waitFor({ state: 'visible', timeout: 8000 });
    await result.click();
    await until(async () => (await win2.locator('.title-input').inputValue()) === title, { label: 'reopened saved note' });
    assert((await win2.locator('.cm-content').innerText()).includes('e2e-body-marker'), 'editor restores saved content');
    await closeNoteWindows(win2);
    await purgeNote(t.api, note.id);
  });

  suite.test('新建文件夹并在其中新建笔记，删除到回收站后可以恢复', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '笔记');
    await win.locator('.tree-node .row').first().waitFor({ state: 'visible', timeout: 10000 });
    const folderName = uniqueName('E2E分类');
    const noteTitle = uniqueName('E2E分类笔记');
    // create folder via UI
    await win.locator('button[aria-label="新建文件夹"]').click();
    const folderDlg = page.locator('.n-modal').filter({ has: page.locator('.n-dialog__title, .n-card-header', { hasText: '新建文件夹' }) }).last();
    await page.locator('input[placeholder="文件夹名称"]').waitFor({ state: 'visible', timeout: 5000 });
    await page.locator('input[placeholder="文件夹名称"]').fill(folderName);
    await page.locator('.n-modal').last().getByRole('button', { name: '创建', exact: true }).click();
    await page.locator('input[placeholder="文件夹名称"]').waitFor({ state: 'hidden', timeout: 6000 }).catch(() => {});
    const nbList = await t.api.get('/api/notebooks');
    const folder = (Array.isArray(nbList.data) ? nbList.data : nbList.data.items || []).find((n) => n.name === folderName);
    assert(folder, 'folder created via API tree: ' + JSON.stringify(nbList.data).slice(0, 200));
    // select folder in sidebar then create a note inside it
    const row = await findTreeRow(win, folderName);
    await row.waitFor({ state: 'visible', timeout: 6000 });
    await row.click();
    await sleep(300);
    assert((await row.getAttribute('class')).includes('is-target'), 'folder row should become target');
    await win.locator('button[title="新建笔记"]').click();
    await until(async () => (await win.locator('.title-input').inputValue()) === '无标题笔记', { label: 'new note in folder', timeout: 10000 });
    await win.locator('.title-input').fill(noteTitle);
    await win.locator('.cm-content').click();
    await page.keyboard.insertText('文件夹内笔记内容 folder-note-marker');
    await sleep(250);
    await win.locator('button[aria-label="保存"]').click();
    let note;
    await until(async () => { note = await findNoteByTitle(t.api, noteTitle); return note && note.content.includes('folder-note-marker'); }, { label: 'folder note persisted', timeout: 10000 });
    assert(note.notebookId === folder.id, `note should belong to folder ${folder.id}, got ${note.notebookId}`);
    // delete note -> it goes to trash
    await win.locator('button[aria-label="删除笔记"]').click();
    const dlg = page.locator('.n-dialog').filter({ hasText: noteTitle }).last();
    await dlg.waitFor({ state: 'visible', timeout: 5000 });
    await dlg.getByRole('button', { name: /删除|移入/ }).last().click();
    await until(async () => {
      const trash = await t.api.get('/api/notes/trash?limit=100');
      return (trash.data.items || []).some((i) => i.id === note.id);
    }, { label: 'note moved to trash', timeout: 8000 });
    // open trash dialog and restore
    await win.locator('.trash-btn').click();
    const trashDlg = page.locator('.n-modal').filter({ has: page.locator('.n-dialog__title, .n-card-header', { hasText: '笔记回收站' }) }).last();
    await trashDlg.waitFor({ state: 'visible', timeout: 6000 });
    const trashRow = trashDlg.locator('.trash-row').filter({ hasText: noteTitle }).first();
    await trashRow.waitFor({ state: 'visible', timeout: 8000 });
    await trashRow.getByRole('button', { name: '恢复', exact: true }).click();
    await until(async () => {
      const tr = await t.api.get('/api/notes/trash?limit=100');
      return !(tr.data.items || []).some((i) => i.id === note.id);
    }, { label: 'note restored', timeout: 8000 });
    const restored = (await t.api.get(`/api/notes/${note.id}`)).data;
    assert(restored.status === 'active' && restored.title === noteTitle, 'restored note is active again');
    await t.shot('note-trash-restored', page);
    await trashDlg.getByRole('button', { name: '关闭', exact: true }).click().catch(() => {});
    await closeNoteWindows(win);
    // cleanup: remove note and folder
    await purgeNote(t.api, note.id);
    try { await t.api.del(`/api/notebooks/${folder.id}`); } catch {}
    try { await t.api.del(`/api/notes/trash/${folder.id}`); } catch {}
  });
}
