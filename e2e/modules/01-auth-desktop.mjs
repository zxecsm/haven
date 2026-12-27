import {
  BASE, ADMIN, gotoDesktop, openApp, closeAllWindows, dismissWelcome, sleep, until, assert,
} from '../lib.mjs';

export default function register(suite) {
  suite.test('未登录访问桌面会跳转到登录页', async (t) => {
    const page = await t.page({ login: false });
    await page.goto(`${BASE}/`, { waitUntil: 'domcontentloaded' });
    await page.waitForURL(/\/login/, { timeout: 10000 });
    assert(page.url().includes('/login'), 'should land on /login, got ' + page.url());
    await page.getByPlaceholder('用户名').waitFor({ state: 'visible' });
    await page.getByPlaceholder('密码').waitFor({ state: 'visible' });
    await page.getByRole('button', { name: '进入桌面' }).waitFor({ state: 'visible' });
  });

  suite.test('错误密码登录被拒绝且停留在登录页', async (t) => {
    const page = await t.page({ login: false });
    await page.goto(`${BASE}/login`, { waitUntil: 'domcontentloaded' });
    await page.getByPlaceholder('用户名').fill(ADMIN.username);
    await page.getByPlaceholder('密码').fill('definitely-wrong-password');
    await page.getByRole('button', { name: '进入桌面' }).click();
    const msg = page.locator('.n-message').filter({ hasText: /密码|错误|失败|不正确/ }).last();
    await msg.waitFor({ state: 'visible', timeout: 8000 });
    await sleep(300);
    assert(page.url().includes('/login'), 'should stay on /login, got ' + page.url());
    assert((await page.locator('.window-frame').count()) === 0, 'no desktop window should open');
    await t.shot('wrong-password-message', page);
  });

  suite.test('正确凭据登录进入桌面并保持会话（刷新后仍在桌面）', async (t) => {
    const page = await t.page({ login: false });
    await page.goto(`${BASE}/login`, { waitUntil: 'domcontentloaded' });
    await page.getByPlaceholder('用户名').fill(ADMIN.username);
    await page.getByPlaceholder('密码').fill(ADMIN.password);
    await page.getByRole('button', { name: '进入桌面' }).click();
    await page.waitForURL(`${BASE}/`, { timeout: 15000 });
    await page.locator('.desktop').waitFor({ state: 'visible', timeout: 15000 });
    await sleep(800);
    // first login auto-opens the welcome window
    const welcome = page.locator('.window-frame').filter({ has: page.locator('.title', { hasText: '欢迎' }) });
    if (await welcome.count()) {
      assert(await welcome.first().isVisible(), 'welcome window visible on first login');
    }
    await dismissWelcome(page);
    const heroText = await page.locator('.desktop .hero').innerText();
    assert(heroText.includes('你好，管理员') || heroText.includes('管理员'), 'hero should greet 管理员, got: ' + heroText.slice(0, 80));
    assert(await page.locator('.taskbar').isVisible(), 'taskbar visible');
    assert(await page.locator('.desktop .clock-button').isVisible(), 'clock visible');
    // reload keeps the session
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator('.desktop').waitFor({ state: 'visible', timeout: 15000 });
    await sleep(600);
    assert(page.url() === `${BASE}/`, 'reload should stay on desktop, got ' + page.url());
    const heroText2 = await page.locator('.desktop .hero').innerText();
    assert(heroText2.includes('管理员'), 'greeting after reload');
  });

  suite.test('启动器搜索应用并打开窗口', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    await page.locator('.taskbar .user-button').click();
    const panel = page.locator('.launcher-panel');
    await panel.waitFor({ state: 'visible', timeout: 5000 });
    const appCount = await panel.locator('.launcher-app').count();
    assert(appCount >= 12, 'launcher should list desktop apps, got ' + appCount);
    await panel.locator('input').first().fill('笔记');
    const items = panel.locator('.launcher-app');
    await until(async () => (await items.count()) >= 1 && (await items.first().innerText()).includes('笔记'), { label: 'launcher filter' });
    assert(!(await panel.innerText()).includes('设置'), 'filtered launcher should hide non-matching apps');
    await items.first().click();
    const win = page.locator('.window-frame').filter({ has: page.locator('.title', { hasText: '笔记' }) }).last();
    await win.waitFor({ state: 'visible', timeout: 10000 });
    await panel.waitFor({ state: 'hidden', timeout: 5000 }).catch(() => {});
    // Escape/A close and reopen behavior
    await page.keyboard.press('Escape');
    await closeAllWindows(page);
    assert((await page.locator('.window-frame').count()) === 0, 'all windows closed');
  });

  suite.test('每个桌面应用都可以用快捷键打开并关闭', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const apps = [
      ['聊天', 'c'], ['笔记', 'n'], ['待办', 'd'], ['搜索', 's'], ['文件', 'f'],
      ['书签', 'b'], ['音乐', 'm'], ['壁纸', 'w'], ['图床', 'p'], ['终端', 't'],
      ['分享', 'r'], ['欢迎', 'h'], ['设置', 'o'],
    ];
    const opened = [];
    for (const [label, key] of apps) {
      await page.locator('.desktop').click({ position: { x: 720, y: 120 } }).catch(() => {});
      await page.keyboard.press(key);
      const win = page.locator('.window-frame:not(.is-closing)').filter({ has: page.locator('.title', { hasText: label }) }).last();
      try {
        await win.waitFor({ state: 'visible', timeout: 9000 });
      } catch (e) {
        throw new Error(`shortcut ${key} did not open ${label}: ${(await page.locator('.window-frame .title').allInnerTexts()).join(',')}`);
      }
      // window body should have rendered visible content
      await sleep(350);
      const box = await win.boundingBox();
      assert(box && box.width > 200 && box.height > 150, `${label} window should have a real size`);
      const textLen = (await win.locator('.content, .window-body, main').first().innerText().catch(() => '')).trim().length;
      assert(textLen > 0, `${label} window content should not be empty`);
      opened.push(label);
      await win.locator('.titlebar button[title="关闭"]').last().click({ force: true });
      await win.waitFor({ state: 'detached', timeout: 6000 }).catch(async () => {
        await until(async () => (await page.locator('.window-frame:not(.is-closing)').count()) === 0 || !(await win.isVisible().catch(() => false)), { label: label + ' close' });
      });
      await page.keyboard.press('Escape').catch(() => {});
      await sleep(200);
    }
    assert(opened.length === apps.length, 'all apps opened');
    await t.shot('all-apps-closed', page);
  });

  suite.test('窗口操作：最大化/还原、置顶、最小化/恢复、拖动、双击标题栏、刷新', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '笔记');
    const before = await win.boundingBox();
    // drag by titlebar
    const tb = await win.locator('.titlebar').boundingBox();
    const startX = tb.x + tb.width * 0.35;
    const startY = tb.y + tb.height / 2;
    await page.mouse.move(startX, startY);
    await page.mouse.down();
    await page.mouse.move(startX + 70, startY + 40, { steps: 8 });
    await page.mouse.up();
    await sleep(250);
    const after = await win.boundingBox();
    assert(Math.abs(after.x - before.x - 70) < 12 && Math.abs(after.y - before.y - 40) < 12, `drag should move window (before ${JSON.stringify(before)}, after ${JSON.stringify(after)})`);
    // maximize button
    await win.locator('.titlebar button[title="最大化"]').click();
    await until(async () => (await win.getAttribute('class')).includes('is-maximized'), { label: 'maximized class' });
    await sleep(450);
    const maxBox = await win.boundingBox();
    const vp = page.viewportSize();
    assert(maxBox.width >= vp.width - 2 && maxBox.height >= vp.height - 90, `maximized window should fill desktop (${JSON.stringify(maxBox)} in ${JSON.stringify(vp)}, before ${JSON.stringify(before)})`);
    await win.locator('.titlebar button[title="最大化"]').click();
    await until(async () => !(await win.getAttribute('class')).includes('is-maximized'), { label: 'restored class' });
    await sleep(450);
    // always on top toggle
    const pin = win.locator('.titlebar button[title="置顶窗口"]');
    await pin.click();
    await win.locator('.titlebar button[title="取消置顶"]').waitFor({ state: 'visible' });
    await win.locator('.titlebar button[title="取消置顶"]').click();
    await win.locator('.titlebar button[title="置顶窗口"]').waitFor({ state: 'visible' });
    // minimize and restore via taskbar task
    await win.locator('.titlebar button[title="最小化"]').click();
    await until(async () => (await win.getAttribute('class')).includes('is-minimized'), { label: 'minimized class' });
    await page.locator('.taskbar .task').filter({ hasText: '笔记' }).first().click();
    await until(async () => !(await win.getAttribute('class')).includes('is-minimized'), { label: 'restored from taskbar' });
    // reload window button keeps window alive
    const frameId = await win.getAttribute('data-win-id');
    await win.locator('.titlebar button[title="刷新窗口"]').click();
    await sleep(900);
    const winAfterReload = page.locator(`.window-frame[data-win-id="${frameId}"]`);
    assert(await winAfterReload.isVisible(), 'window still visible after refresh');
    await winAfterReload.locator('.content').waitFor({ state: 'visible' });
    // X shortcut closes all windows
    await winAfterReload.locator('.content').click({ position: { x: 300, y: 100 } }).catch(() => {});
    await page.keyboard.press('Escape');
    await page.keyboard.press('x');
    await until(async () => (await page.locator('.window-frame').count()) === 0, { label: 'X closes all windows', timeout: 5000 });
  });

  suite.test('双击标题栏可以最大化并再次双击还原', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '笔记');
    await win.locator('.titlebar').dblclick({ position: { x: 200, y: 12 } });
    await until(async () => (await win.getAttribute('class')).includes('is-maximized'), { label: 'dblclick maximize' });
    await sleep(350);
    const tb = await win.locator('.titlebar').boundingBox();
    await page.mouse.dblclick(tb.x + tb.width * 0.45, tb.y + tb.height / 2);
    await sleep(500);
    const cls = await win.getAttribute('class');
    assert(!cls.includes('is-maximized'), '双击最大化窗口的标题栏应还原窗口，但窗口仍然处于最大化状态（pointerdown 先还原、dblclick 又最大化）');
  });

  suite.test('从启动器退出登录并回到登录页', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    await page.locator('.taskbar .user-button').click();
    await page.locator('.launcher-panel').waitFor({ state: 'visible' });
    await page.locator('.launcher-panel button[title="退出登录"]').click();
    await page.waitForURL(/\/login/, { timeout: 10000 });
    await page.getByPlaceholder('用户名').waitFor({ state: 'visible' });
    // after logout, visiting / redirects to login again
    await page.goto(`${BASE}/`, { waitUntil: 'domcontentloaded' });
    await page.waitForURL(/\/login/, { timeout: 10000 });
    assert(page.url().includes('/login'), 'should require login after logout');
  });
}
