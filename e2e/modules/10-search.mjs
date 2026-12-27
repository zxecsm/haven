import path from 'node:path';
import {
  gotoDesktop,
  openApp,
  sleep,
  until,
  assert,
  uniqueName,
  dialogByTitle,
  waitToast,
  ensureFixtures,
  FIXTURES,
  makePng,
} from '../lib.mjs';
import fs from 'node:fs';

async function engines(api) {
  const r = await api.get('/api/search/engines');
  return r.data;
}
async function history(api) {
  const r = await api.get('/api/search/history');
  return r.data.items || [];
}
async function recentBookmarks(api) {
  const r = await api.get('/api/search/bookmark-history');
  return r.data.items || [];
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(350);
}

export default function register(suite) {
  suite.test('搜索：默认记录视图、关键词匹配书签/历史、分栏切换与网址识别', async (t) => {
    const hist = await history(t.api);
    assert(hist.length >= 10, 'seed search history >= 10');
    const recent = await recentBookmarks(t.api);
    assert(recent.length >= 8, 'seed recent bookmarks >= 8');

    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '搜索');
    const app = win.locator('.search-app');
    const input = app.locator('.hero .h-search__input');
    await input.waitFor({ state: 'visible', timeout: 10000 });
    await app.locator('.chips .chip').first().waitFor({ state: 'visible', timeout: 8000 });

    // 默认：最近搜索 chips 与最近打开书签
    const chipTexts = await app.locator('.chips .chip').allInnerTexts();
    assert(chipTexts.some((x) => x.includes('测试数据搜索历史 001')), 'recent chip shows seed 001: ' + chipTexts.join('|'));
    assert(chipTexts.length <= 12, 'recent chips capped at 12, got ' + chipTexts.length);
    assert((await app.locator('.bookmark').count()) === 8, 'recent bookmark cards count 8');
    const bmNames = await app.locator('.bookmark .bookmark-name').allInnerTexts();
    assert(bmNames.some((x) => x.includes('测试数据书签 001')), 'recent bookmark shows seed 001');
    // 引擎按钮默认显示
    const engBtn = app.locator('.engine-select-btn');
    assert((await engBtn.getAttribute('title')).includes('当前：测试数据搜索 1'), 'default engine title: ' + (await engBtn.getAttribute('title')));

    // 清空弹窗取消不清空
    const sections = app.locator('.section');
    await sections.filter({ hasText: '最近搜索' }).locator('.clear-all').click();
    let dlg = page.locator('.n-dialog').filter({ hasText: '所有搜索历史都会被删除' }).last();
    await dlg.waitFor({ state: 'visible', timeout: 5000 });
    await dlg.getByRole('button', { name: '取消', exact: true }).click();
    await dlg.waitFor({ state: 'hidden', timeout: 5000 });
    assert((await history(t.api)).length === hist.length, 'cancel clear history keeps data');

    await sections.filter({ hasText: '最近打开书签' }).locator('.clear-all').click();
    dlg = page.locator('.n-dialog').filter({ hasText: '最近打开的书签记录' }).last();
    await dlg.waitFor({ state: 'visible', timeout: 5000 }).catch(async () => {
      // 文案可能不同，取任意确认弹窗并取消
      dlg = page.locator('.n-dialog').last();
      await dlg.waitFor({ state: 'visible', timeout: 3000 });
    });
    await dlg.getByRole('button', { name: '取消', exact: true }).click();
    await dlg.waitFor({ state: 'hidden', timeout: 5000 });
    assert((await recentBookmarks(t.api)).length === recent.length, 'cancel clear recent keeps data');

    // 关键词匹配书签（精确匹配书签标题）
    await input.fill('测试数据书签 001');
    await until(async () => (await app.locator('.result-col').first().locator('.row').count()) >= 1, { label: 'bookmark match appears', timeout: 8000 });
    const bmRows = app.locator('.result-col').first().locator('.row');
    assert((await bmRows.first().innerText()).includes('测试数据书签 001'), 'bookmark match row title');
    assert((await app.locator('.result-tabs button').filter({ hasText: '书签匹配' }).innerText()).includes('书签匹配 1'), 'tab bookmark count 1: ' + (await app.locator('.result-tabs button').filter({ hasText: '书签匹配' }).innerText()));
    // 切到书签匹配单栏
    await app.locator('.result-tabs button').filter({ hasText: '书签匹配' }).click();
    assert((await app.locator('.result-grid').getAttribute('class')).includes('single'), 'bookmarks single column mode');
    assert((await app.locator('.result-col').count()) === 1, 'bookmarks tab hides history col');
    // 切到搜索历史单栏（无匹配）
    await app.locator('.result-tabs button').filter({ hasText: '搜索历史' }).click();
    await app.locator('.cat-empty').filter({ hasText: '没有匹配的搜索历史' }).waitFor({ state: 'visible', timeout: 6000 });

    // 关键词匹配历史
    await app.locator('.result-tabs button').filter({ hasText: '双栏' }).click();
    await input.fill('测试数据搜索历史 001');
    await until(async () => (await app.locator('.result-col').nth(1).locator('.row').count()) >= 1, { label: 'history match appears', timeout: 6000 });
    const histRow = app.locator('.result-col').nth(1).locator('.row').filter({ hasText: '测试数据搜索历史 001' }).first();
    assert((await histRow.locator('.row-sub').innerText()).includes('测试数据搜索 2'), 'history row shows engine name');
    // 点击历史行回填输入框
    await histRow.click();
    await until(async () => (await input.inputValue()) === '测试数据搜索历史 001', { label: 'history row fills input', timeout: 5000 });

    // 通用关键词：双栏同时有结果
    await input.fill('测试数据');
    await until(async () => (await app.locator('.result-col').nth(0).locator('.row').count()) > 0 && (await app.locator('.result-col').nth(1).locator('.row').count()) > 0, { label: 'both columns matched', timeout: 8000 });
    await t.shot('search-results', page);

    // 无结果提示
    await input.fill('zzz绝对不存在的结果' + Date.now());
    await until(async () => (await app.innerText()).includes('没有匹配的书签或历史'), { label: 'no results hint', timeout: 8000 });

    // 超过 100 字的长度限制
    await input.fill('a'.repeat(101));
    await until(async () => (await app.innerText()).includes('书签搜索最多支持 100 个字'), { label: 'too long query error', timeout: 5000 });

    // 网址识别：直接打开提示
    await input.fill('https://example.com/e2e-direct');
    await app.locator('.direct-open').waitFor({ state: 'visible', timeout: 6000 });
    assert((await app.locator('.direct-open-url').innerText()).includes('example.com/e2e-direct'), 'direct open url displayed');
    assert((await app.locator('.direct-open-alt').innerText()).includes('搜索'), 'direct open alt search button');
    await t.shot('search-direct-open', page);

    // 清除按钮回到默认视图
    await app.locator('.h-search__clear').click();
    await until(async () => (await input.inputValue()) === '' && (await app.locator('.chips .chip').count()) > 0, { label: 'clear input returns default view', timeout: 5000 });
    await closeWin(win);
  });

  suite.test('搜索：搜索引擎切换与管理（添加、编辑、删除、图标上传）', async (t) => {
    ensureFixtures();
    const original = await engines(t.api);
    const originalCurrent = original.currentEngineId;
    assert(original.items.length >= 4, 'seed engines >= 4');
    const second = original.items.find((x) => x.name === '测试数据搜索 2');
    assert(second, 'seed engine 2 exists');
    const engName = uniqueName('E2E引擎');
    const editedName = engName + '-改';
    const page = await t.page();
    let engineId = null;
    try {
      await gotoDesktop(page);
      const win = await openApp(page, '搜索');
      const app = win.locator('.search-app');
      await app.locator('.engine-select-btn').waitFor({ state: 'visible', timeout: 10000 });
      await app.locator('.chips .chip').first().waitFor({ state: 'visible', timeout: 8000 });

      // 切换当前搜索引擎
      await app.locator('.engine-select-btn').click();
      await app.locator('.engine-menu').waitFor({ state: 'visible', timeout: 5000 });
      const menuNames = await app.locator('.engine-menu-item .engine-menu-name').allInnerTexts();
      assert(menuNames.some((x) => x.includes('测试数据搜索 2')), 'engine menu lists seed engine 2');
      await app.locator('.engine-menu-item').filter({ hasText: '测试数据搜索 2' }).click();
      await app.locator('.engine-menu').waitFor({ state: 'hidden', timeout: 4000 });
      await until(async () => (await engines(t.api)).currentEngineId === second.id, { label: 'current engine switched to seed 2', timeout: 6000 });
      assert((await app.locator('.engine-select-btn').getAttribute('title')).includes('测试数据搜索 2'), 'engine button reflects switch');

      // 打开管理弹窗
      await app.locator('.engine-select-btn').click();
      await app.locator('.engine-menu-manage').click();
      const dlg = dialogByTitle(page, '搜索引擎管理');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      assert((await dlg.locator('.engine-row').count()) >= 4, 'manager lists seed engines');

      // 添加搜索引擎
      await dlg.getByRole('button', { name: '添加搜索引擎', exact: true }).click();
      await dlg.locator('.engine-form').waitFor({ state: 'visible', timeout: 5000 });
      const form = dlg.locator('.engine-form');
      assert((await form.locator('.engine-form-title').innerText()).includes('添加搜索引擎'), 'add form title');
      await form.locator('.n-form-item').filter({ hasText: '名称' }).locator('input').fill(engName);
      await form.locator('.n-form-item').filter({ hasText: '字母' }).locator('input').fill('E');
      await form.locator('.n-form-item').filter({ hasText: '搜索地址' }).locator('input').fill('https://example.com/e2e-search?q={query}');
      // 上传图标，避免保存时自动抓取外网
      const iconPath = path.join(FIXTURES, `${engName}.png`);
      fs.writeFileSync(iconPath, makePng(32, 32, [200, 80 + (Date.now() % 100), 90, 255]));
      await dlg.locator('input[type="file"][accept*="image"]').setInputFiles(iconPath);
      await waitToast(page, '图标已上传', 8000);
      await t.shot('search-engine-form', page);
      await form.locator('.form-actions').getByRole('button', { name: '保存', exact: true }).click();
      await until(async () => {
        const item = (await engines(t.api)).items.find((x) => x.name === engName);
        if (item) engineId = item.id;
        return Boolean(item);
      }, { label: 'engine created', timeout: 10000 });
      await waitToast(page, '搜索引擎已保存');
      const created = (await engines(t.api)).items.find((x) => x.id === engineId);
      assert(created.letter === 'E', 'engine letter saved: ' + created.letter);
      assert(created.url === 'https://example.com/e2e-search?q={query}', 'engine url saved');
      assert(created.icon, 'engine icon saved');
      await form.waitFor({ state: 'hidden', timeout: 5000 });
      const newRow = dlg.locator('.engine-row').filter({ hasText: engName });
      await newRow.waitFor({ state: 'visible', timeout: 6000 });

      // 编辑刚添加的引擎
      await newRow.getByRole('button', { name: '编辑', exact: true }).click();
      await form.waitFor({ state: 'visible', timeout: 5000 });
      assert((await form.locator('.engine-form-title').innerText()).includes('编辑搜索引擎'), 'edit form title');
      assert((await form.locator('.n-form-item').filter({ hasText: '名称' }).locator('input').inputValue()) === engName, 'edit form prefilled name');
      await form.locator('.n-form-item').filter({ hasText: '名称' }).locator('input').fill(editedName);
      await form.locator('.form-actions').getByRole('button', { name: '保存', exact: true }).click();
      await until(async () => (await engines(t.api)).items.some((x) => x.id === engineId && x.name === editedName), { label: 'engine edited', timeout: 8000 });
      await form.waitFor({ state: 'hidden', timeout: 5000 });
      await dlg.locator('.engine-row').filter({ hasText: editedName }).waitFor({ state: 'visible', timeout: 6000 });

      // 关闭管理弹窗后，主界面引擎菜单能看到新引擎
      await dlg.locator('.manager-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await app.locator('.engine-select-btn').click();
      await app.locator('.engine-menu-item').filter({ hasText: editedName }).waitFor({ state: 'visible', timeout: 6000 });
      assert((await app.locator('.engine-menu-item').count()) === original.items.length + 1, 'engine menu includes new engine');

      // 删除新引擎
      await app.locator('.engine-menu-manage').click();
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      const editRow = dlg.locator('.engine-row').filter({ hasText: editedName });
      await editRow.getByRole('button', { name: '删除', exact: true }).click();
      const congrats = page.locator('.n-dialog').filter({ hasText: `确定删除「${editedName}」吗` }).last();
      await congrats.waitFor({ state: 'visible', timeout: 5000 });
      await congrats.getByRole('button', { name: '删除', exact: true }).click();
      await until(async () => !(await engines(t.api)).items.some((x) => x.id === engineId), { label: 'engine deleted', timeout: 8000 });
      await waitToast(page, '已删除');
      await until(async () => (await dlg.locator('.engine-row').filter({ hasText: editedName }).count()) === 0, { label: 'engine row removed', timeout: 6000 });
      engineId = null;
      await dlg.locator('.manager-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await closeWin(win);
    } finally {
      if (engineId) {
        const cur = (await engines(t.api)).items.find((x) => x.id === engineId);
        if (cur) await t.api.del(`/api/search/engines/${engineId}?expectedUpdatedAt=${cur.updatedAt}`, undefined, { allowError: true }).catch(() => {});
      }
      if (originalCurrent) {
        await t.api.put('/api/search/current-engine', { engineId: originalCurrent }, { allowError: true }).catch(() => {});
      }
    }
  });
}
