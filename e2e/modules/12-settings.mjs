import crypto from 'node:crypto';
import http from 'node:http';
import {
  ADMIN,
  BASE,
  Api,
  gotoDesktop,
  openApp,
  closeAllWindows,
  sleep,
  until,
  assert,
  uniqueName,
  waitToast,
  ensureFixtures,
  makePng,
} from '../lib.mjs';

const CLIPBOARD = ['clipboard-read', 'clipboard-write'];

/* ------------------------------ helpers ------------------------------ */

function tempUsername(prefix = 'e2e_set') {
  const rand = Math.random().toString(36).slice(2, 6);
  return `${prefix}_${Date.now().toString(36)}_${rand}`.slice(0, 32);
}

async function createTempUser(api, { username, displayName, password, role = 'member' }) {
  const res = await api.post('/api/admin/users', { username, displayName, password, role });
  return res.data;
}

async function removeTempUser(api, id) {
  if (!id) return;
  await api.del(`/api/admin/users/${id}`, undefined, { allowError: true });
}

async function findAdminUser(api, q) {
  const res = await api.get(`/api/admin/users?q=${encodeURIComponent(q)}&pageSize=50`);
  return (res.data.items || []).find((u) => u.username === q) || null;
}

function base32Decode(input) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  const s = input.toUpperCase().replace(/=+$/, '');
  const out = [];
  let bits = 0;
  let value = 0;
  for (const ch of s) {
    const idx = alphabet.indexOf(ch);
    if (idx < 0) continue;
    value = (value << 5) | idx;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      out.push((value >>> bits) & 0xff);
    }
  }
  return Buffer.from(out);
}

function totpCode(secret, at = Date.now()) {
  const key = base32Decode(secret);
  const counter = Math.floor(at / 1000 / 30);
  const buf = Buffer.alloc(8);
  buf.writeUInt32BE(Math.floor(counter / 0x100000000), 0);
  buf.writeUInt32BE(counter >>> 0, 4);
  const digest = crypto.createHmac('sha1', key).update(buf).digest();
  const offset = digest[digest.length - 1] & 0x0f;
  const binary =
    ((digest[offset] & 0x7f) << 24) |
    (digest[offset + 1] << 16) |
    (digest[offset + 2] << 8) |
    digest[offset + 3];
  return String(binary % 1000000).padStart(6, '0');
}

async function openSettings(page) {
  await gotoDesktop(page);
  const win = await openApp(page, '设置');
  const app = win.locator('.settings-app');
  await app.waitFor({ state: 'visible', timeout: 10000 });
  await sleep(250);
  return { win, app };
}

async function switchTab(app, title) {
  await app.locator(`aside.tabs button.tab[title="${title}"]`).click();
  await sleep(200);
  return app.locator('main.content > section.panel').first();
}

function warnDialog(page, title) {
  return page.locator('.n-dialog').filter({ hasText: title }).last();
}

async function confirmWarning(page, title, buttonText) {
  const dlg = warnDialog(page, title);
  await dlg.waitFor({ state: 'visible', timeout: 7000 });
  await dlg.getByRole('button', { name: buttonText, exact: true }).click();
  return dlg;
}

function formDialog(page, title) {
  return page.locator('.n-modal').filter({ hasText: title }).last();
}

async function clickSelect(page, selectLocator, optionLabel) {
  await selectLocator.locator('.h-select-trigger').click();
  const opt = page.locator('.h-select-option:visible').filter({ hasText: optionLabel }).first();
  await opt.waitFor({ state: 'visible', timeout: 5000 });
  await opt.click();
  await sleep(200);
}

async function blockByTitle(scope, title) {
  const h3 = scope.page().locator('h3', { hasText: title });
  return scope.locator('article.block, article.row').filter({ has: h3 }).first();
}

function notifForwardShape(f) {
  return {
    enabled: f.enabled,
    method: f.method,
    url: f.url,
    headers: f.headers,
    body: f.body,
    contentType: f.contentType,
    kinds: f.kinds,
  };
}

/* ------------------------------ tests ------------------------------ */

export default function register(suite) {
  suite.test('设置：admin 资料/头像、桌面固定、通知与同步保存恢复', async (t) => {
    const fixtures = ensureFixtures();
    const me0 = (await t.api.get('/api/users/me')).data;
    const notif0 = (await t.api.get('/api/notifications/settings')).data;
    const page = await t.page({ contextOptions: { permissions: CLIPBOARD } });
    // 本地测试接收端：固定返回 500，用于验证“测试发送”失败弹窗
    const failServer = http.createServer((req, res) => {
      res.writeHead(500, { 'Content-Type': 'text/plain' });
      res.end('e2e-failure');
    });
    await new Promise((resolve) => failServer.listen(0, '127.0.0.1', resolve));
    const failPort = failServer.address().port;
    try {
      const { app } = await openSettings(page);
      const originalTabs = await app.locator('aside.tabs button.tab').evaluateAll((els) =>
        els.map((el) => el.getAttribute('title')),
      );
      assert(
        originalTabs.join(',') === '资料,安全,桌面,通知与同步,系统',
        'admin tabs mismatch: ' + originalTabs.join(','),
      );

      /* ---------------- 资料 ---------------- */
      let panel = app.locator('main.content > section.panel').first();
      await panel.locator('.avatar-row').waitFor({ state: 'visible', timeout: 6000 });
      assert((await panel.innerText()).includes('个人资料'), 'profile heading visible');

      // 非法用户名前端校验
      const usernameInput = panel.locator('input[placeholder="字母、数字、下划线，2-32 位"]');
      const displayInput = panel.locator('input[placeholder="显示名称"]');
      await usernameInput.fill('x');
      await panel.getByRole('button', { name: '保存资料', exact: true }).click();
      await waitToast(page, '用户名只能包含字母、数字和下划线，长度 2-32');
      await usernameInput.fill(me0.username);

      // 修改昵称并保存
      const newDisplay = 'E2E 管理员';
      await displayInput.fill(newDisplay);
      await panel.getByRole('button', { name: '保存资料', exact: true }).click();
      await waitToast(page, '资料已保存');
      await until(async () => (await t.api.get('/api/users/me')).data.displayName === newDisplay, {
        label: 'displayName saved',
      });

      // 头像：上传 -> 预览 -> 删除
      if (!me0.avatar) {
        assert((await panel.locator('.avatar img').count()) === 0, 'no avatar initially');
        await panel.locator('input[type=file][accept="image/*"]').setInputFiles(fixtures.pngPath);
        await waitToast(page, '头像已更新', 10000);
        await until(async () => Boolean((await t.api.get('/api/users/me')).data.avatar), {
          label: 'avatar uploaded',
        });
        await panel.locator('.avatar img[alt="头像"]').waitFor({ state: 'visible', timeout: 6000 });
        await panel.getByRole('button', { name: '删除头像', exact: true }).waitFor({ state: 'visible' });
        await panel.locator('.avatar').click();
        await page.locator('.viewer-head').waitFor({ state: 'visible', timeout: 5000 });
        await t.shot('avatar-viewer', page);
        await page.locator('.viewer-head .close').click();
        await page.locator('.viewer-head').waitFor({ state: 'hidden', timeout: 5000 });
        await panel.getByRole('button', { name: '删除头像', exact: true }).click();
        await confirmWarning(page, '删除头像', '删除');
        await until(async () => !(await t.api.get('/api/users/me')).data.avatar, {
          label: 'avatar removed',
        });
        await panel.locator('.avatar.empty').waitFor({ state: 'visible', timeout: 5000 });
      }

      // 恢复昵称
      await displayInput.fill(me0.displayName);
      await panel.getByRole('button', { name: '保存资料', exact: true }).click();
      await until(async () => (await t.api.get('/api/users/me')).data.displayName === me0.displayName, {
        label: 'displayName restored',
      });

      /* ---------------- 桌面 ---------------- */
      panel = await switchTab(app, '桌面');
      await panel.locator('.pin-list .pin-row').first().waitFor({ state: 'visible', timeout: 6000 });
      const pinRows = panel.locator('.pin-list .pin-row');
      assert((await pinRows.count()) >= 10, 'desktop pin list should list apps, got ' + (await pinRows.count()));
      const hint = panel.locator('.pin-hint');
      const parseHint = async () => Number((await hint.innerText()).match(/已固定\s+(\d+)\s*\/\s*5/)[1]);
      const pinned0 = await parseHint();
      // 找一个未固定且可用的应用，固定后再取消
      let toggled = false;
      const rowCount = await pinRows.count();
      for (let i = 0; i < rowCount; i++) {
        const sw = pinRows.nth(i).locator('.n-switch');
        const active = await sw.evaluate((el) => el.classList.contains('n-switch--active'));
        const disabled = await sw.evaluate((el) => el.classList.contains('n-switch--disabled'));
        if (!active && !disabled) {
          const name = await pinRows.nth(i).locator('.pin-name').innerText();
          await sw.click();
          await until(async () => (await parseHint()) === pinned0 + 1, { label: `pin ${name}` });
          await pinRows.nth(i).locator('.n-switch').click();
          await until(async () => (await parseHint()) === pinned0, { label: `unpin ${name}` });
          toggled = true;
          break;
        }
      }
      assert(toggled, 'should find an unpinned app to toggle');

      // 保持常亮
      const awakeBlock = await blockByTitle(panel, '保持常亮与连接');
      const awakeSwitch = awakeBlock.locator('.n-switch');
      await awakeSwitch.click();
      await until(async () => (await page.evaluate(() => localStorage.getItem('haven:keep-awake'))) === 'true', {
        label: 'keep-awake stored true',
      });
      await awakeSwitch.click();
      await until(async () => (await page.evaluate(() => localStorage.getItem('haven:keep-awake'))) === 'false', {
        label: 'keep-awake stored false',
      });

      // 打开欢迎页
      const welcomeBlock = await blockByTitle(panel, '欢迎页与快捷键');
      await welcomeBlock.getByRole('button', { name: '打开欢迎页', exact: true }).click();
      const welcomeWin = page.locator('.window-frame').filter({ has: page.locator('.title', { hasText: '欢迎' }) }).last();
      await welcomeWin.waitFor({ state: 'visible', timeout: 6000 });
      await sleep(300);
      await welcomeWin.locator('.titlebar button[title="关闭"]').last().click({ force: true });
      await welcomeWin.waitFor({ state: 'hidden', timeout: 5000 });

      // 安装到桌面 -> 安装指南
      const installBlock = await blockByTitle(panel, '安装到桌面');
      await installBlock.locator('.actions button').click();
      const guide = page.locator('.n-dialog').filter({ hasText: '知道了' }).last();
      await guide.waitFor({ state: 'visible', timeout: 5000 });
      const guideText = await guide.innerText();
      assert(/Chrome|Edge|地址栏|安装/.test(guideText), 'install guide dialog content: ' + guideText.slice(0, 120));
      await guide.getByRole('button', { name: '知道了', exact: true }).click();
      await guide.waitFor({ state: 'hidden', timeout: 5000 });
      await t.shot('settings-desktop', page);

      /* ---------------- 通知与同步 ---------------- */
      panel = await switchTab(app, '通知与同步');
      const forwardBlock = await blockByTitle(panel, '转发到外部应用');
      const urlInput = forwardBlock.locator('input[placeholder^="https://example.com/webhook"]');
      await until(async () => (await urlInput.inputValue()) === notif0.forward.url, {
        label: 'notify settings loaded',
      });
      const headersInput = forwardBlock.locator('textarea').first();
      const bodyInput = forwardBlock.locator('textarea').nth(1);

      // 隐身
      const stealthRow = await blockByTitle(panel, '隐身');
      const stealthSwitch = stealthRow.locator('.n-switch');
      await stealthSwitch.click();
      await until(async () => (await t.api.get('/api/users/me')).data.stealth === !me0.stealth, {
        label: 'stealth toggled',
      });
      await stealthSwitch.click();
      await until(async () => (await t.api.get('/api/users/me')).data.stealth === me0.stealth, {
        label: 'stealth restored',
      });

      // 转发设置校验与保存
      assert((await forwardBlock.locator('.kind-grid .n-checkbox').count()) === 6, '6 forward kinds');
      const kindsText = await forwardBlock.locator('.kind-grid').innerText();
      assert(kindsText.includes('聊天消息') && kindsText.includes('外部收信通知'), 'forward kind labels');

      await headersInput.fill('not-json');
      await forwardBlock.getByRole('button', { name: '保存转发设置', exact: true }).click();
      await waitToast(page, '请求头不是合法的 JSON');

      const tempUrl = `http://127.0.0.1:${failPort}/e2e-webhook-${Date.now().toString(36)}`;
      await urlInput.fill(tempUrl);
      await headersInput.fill('{"X-E2E":"1"}');
      await forwardBlock.getByRole('button', { name: '保存转发设置', exact: true }).click();
      await waitToast(page, '转发设置已保存');
      await until(async () => (await t.api.get('/api/notifications/settings')).data.forward.url === tempUrl, {
        label: 'forward url saved',
      });
      // 防止与后续“保存转发设置”toast 混淆
      const savedForward = (await t.api.get('/api/notifications/settings')).data.forward;
      assert(
        JSON.stringify(savedForward.headers) === JSON.stringify({ 'X-E2E': '1' }),
        'forward headers saved: ' + JSON.stringify(savedForward.headers),
      );
      assert(
        JSON.stringify(savedForward.kinds) === JSON.stringify(notif0.forward.kinds),
        'kinds must not change',
      );

      // 测试发送（连接被拒绝）
      await forwardBlock.getByRole('button', { name: '测试发送', exact: true }).click();
      const failDlg = warnDialog(page, '目标接口返回失败');
      await failDlg.waitFor({ state: 'visible', timeout: 10000 });
      const failText = await failDlg.innerText();
      assert(
        failText.includes('HTTP 500') && failText.includes('尝试'),
        'forward test failure dialog shows HTTP 500 + attempts: ' + failText.slice(0, 160),
      );
      await t.shot('forward-test-failure', page);
      // dialog.error 没有操作按钮，按 useSafeDialog 约定点击遮罩关闭
      await page.mouse.click(30, 700);
      await failDlg.waitFor({ state: 'hidden', timeout: 5000 });

      // 恢复转发设置
      await urlInput.fill(notif0.forward.url);
      await headersInput.fill(JSON.stringify(notif0.forward.headers, null, 2));
      await bodyInput.fill(notif0.forward.body);
      await forwardBlock.getByRole('button', { name: '保存转发设置', exact: true }).click();
      await until(
        async () => {
          const f = (await t.api.get('/api/notifications/settings')).data.forward;
          return JSON.stringify(notifForwardShape(f)) === JSON.stringify(notifForwardShape(notif0.forward));
        },
        { label: 'forward settings restored', timeout: 8000 },
      );

      // 收信设置
      const receiveBlock = await blockByTitle(panel, '接收外部通知');
      const receiveInput = receiveBlock.locator('input[readonly]');
      const expectedUrl = `${new URL(BASE).origin}/api/s/${notif0.receive.token}`;
      await until(async () => (await receiveInput.inputValue()) === expectedUrl, {
        label: 'receive url shown',
      });
      await receiveBlock.getByRole('button', { name: '复制', exact: true }).click();
      await waitToast(page, '收信地址已复制');

      await receiveBlock.getByRole('button', { name: '重新生成', exact: true }).click();
      const rotateDlg = warnDialog(page, '重新生成收信地址');
      await rotateDlg.waitFor({ state: 'visible', timeout: 5000 });
      await rotateDlg.getByRole('button', { name: '取消', exact: true }).click();
      await rotateDlg.waitFor({ state: 'hidden', timeout: 5000 });
      assert(
        (await t.api.get('/api/notifications/settings')).data.receive.token === notif0.receive.token,
        'rotate cancelled keeps token',
      );

      const receiveSwitch = receiveBlock.locator('.block-head .n-switch');
      if (notif0.receive.enabled) {
        await receiveSwitch.click();
        await receiveBlock.getByRole('button', { name: '保存收信设置', exact: true }).click();
        await waitToast(page, '收信接口已关闭');
        await until(async () => (await t.api.get('/api/notifications/settings')).data.receive.enabled === false, {
          label: 'receive disabled',
        });
        await receiveSwitch.click();
        await receiveBlock.getByRole('button', { name: '保存收信设置', exact: true }).click();
        await waitToast(page, '收信接口已开启');
        await until(async () => (await t.api.get('/api/notifications/settings')).data.receive.enabled === true, {
          label: 'receive enabled',
        });
      } else {
        await receiveSwitch.click();
        await receiveBlock.getByRole('button', { name: '保存收信设置', exact: true }).click();
        await waitToast(page, '收信接口已开启');
        await until(async () => (await t.api.get('/api/notifications/settings')).data.receive.enabled === true, {
          label: 'receive enabled',
        });
        await receiveSwitch.click();
        await receiveBlock.getByRole('button', { name: '保存收信设置', exact: true }).click();
        await waitToast(page, '收信接口已关闭');
        await until(async () => (await t.api.get('/api/notifications/settings')).data.receive.enabled === false, {
          label: 'receive disabled',
        });
      }
      assert(
        (await t.api.get('/api/notifications/settings')).data.receive.token === notif0.receive.token,
        'receive token unchanged',
      );
      await t.shot('settings-notify', page);

      // 最终状态校验
      const meEnd = (await t.api.get('/api/users/me')).data;
      assert(meEnd.displayName === me0.displayName, 'displayName restored at end');
      assert((meEnd.avatar || '') === (me0.avatar || ''), 'avatar restored at end');
      assert(meEnd.stealth === me0.stealth, 'stealth restored at end');
      const notifEnd = (await t.api.get('/api/notifications/settings')).data;
      assert(
        JSON.stringify(notifForwardShape(notifEnd.forward)) ===
          JSON.stringify(notifForwardShape(notif0.forward)),
        'forward settings restored at end',
      );
      assert(notifEnd.receive.enabled === notif0.receive.enabled, 'receive enabled restored at end');
    } finally {
      await t.api.patch(
        '/api/users/me',
        {
          username: me0.username,
          displayName: me0.displayName,
          stealth: me0.stealth,
          allowRemoteLogin: me0.allowRemoteLogin,
        },
        { allowError: true },
      );
      if (!me0.avatar) await t.api.del('/api/users/avatar', undefined, { allowError: true });
      await t.api.put(
        '/api/notifications/settings',
        {
          forward: notifForwardShape(notif0.forward),
          receive: { enabled: notif0.receive.enabled },
        },
        { allowError: true },
      );
      await new Promise((resolve) => failServer.close(() => resolve()));
    }
  });

  suite.test('设置：转发测试目标不可达（网络错误）的失败处理', async (t) => {
    const ts = Date.now().toString(36);
    const res = await t.api.post(
      '/api/notifications/forward/test',
      {
        enabled: true,
        method: 'POST',
        url: `http://127.0.0.1:9/e2e-unreachable-${ts}`,
        headers: { 'Content-Type': 'application/json' },
        body: '{"title":"{{title}}"}',
        contentType: 'application/json',
        kinds: ['chat'],
      },
      { allowError: true },
    );
    assert(
      res.status === 200,
      `目标不可达时 /api/notifications/forward/test 期望返回 200 + {ok:false,...} 以展示“目标接口返回失败”弹窗，实际 HTTP ${res.status}: ${String(res.text).slice(0, 200)}`,
    );
    assert(res.data && res.data.ok === false && res.data.status === 0, 'expected ok=false result payload');
  });

  suite.test('设置：临时用户资料/密码/设备/免密登录/Subsonic', async (t) => {
    const fixtures = ensureFixtures();
    const username = tempUsername('e2e_set');
    const displayName = 'E2E 设置用户';
    const initPass = 'InitPass-123';
    const newPass = 'NewPass-456';
    let userId = null;
    let pass = initPass;
    try {
      const created = await createTempUser(t.api, { username, displayName, password: initPass });
      userId = created.id;
      const page = await t.page({
        creds: { username, password: initPass },
        contextOptions: { permissions: CLIPBOARD },
      });

      const { win, app } = await openSettings(page);
      const tabs = await app.locator('aside.tabs button.tab').evaluateAll((els) =>
        els.map((el) => el.getAttribute('title')),
      );
      assert(tabs.join(',') === '资料,安全,桌面,通知与同步', 'member tabs mismatch: ' + tabs.join(','));
      assert((await app.locator('aside.tabs .tabs-foot').innerText()).includes('成员'), 'member role footer');

      /* ---------------- 资料 ---------------- */
      let panel = app.locator('main.content > section.panel').first();
      const displayInput = panel.locator('input[placeholder="显示名称"]');
      const usernameInput = panel.locator('input[placeholder="字母、数字、下划线，2-32 位"]');
      await until(async () => (await displayInput.inputValue()) === displayName, { label: 'profile prefilled' });
      const newDisplay = 'E2E 用户改名';
      await displayInput.fill(newDisplay);
      await panel.getByRole('button', { name: '保存资料', exact: true }).click();
      await waitToast(page, '资料已保存');
      const uapi = new Api();
      await uapi.login(username, pass);
      await until(async () => (await uapi.get('/api/users/me')).data.displayName === newDisplay, {
        label: 'profile displayName saved',
      });
      // 用户名格式校验
      await usernameInput.fill('x');
      await panel.getByRole('button', { name: '保存资料', exact: true }).click();
      await waitToast(page, '用户名只能包含字母、数字和下划线，长度 2-32');
      await usernameInput.fill(username);

      // 上传头像 -> 预览 -> 删除
      await panel.locator('input[type=file][accept="image/*"]').setInputFiles(fixtures.pngPath);
      await waitToast(page, '头像已更新', 10000);
      await until(async () => Boolean((await uapi.get('/api/users/me')).data.avatar), {
        label: 'user avatar uploaded',
      });
      await panel.locator('.avatar img[alt="头像"]').waitFor({ state: 'visible', timeout: 6000 });
      await panel.locator('.avatar').click();
      await page.locator('.viewer-head').waitFor({ state: 'visible', timeout: 5000 });
      await t.shot('user-avatar-viewer', page);
      await page.locator('.viewer-head .close').click();
      await page.locator('.viewer-head').waitFor({ state: 'hidden', timeout: 5000 });
      await panel.getByRole('button', { name: '删除头像', exact: true }).click();
      await confirmWarning(page, '删除头像', '删除');
      await until(async () => !(await uapi.get('/api/users/me')).data.avatar, { label: 'user avatar removed' });
      await panel.locator('.avatar.empty').waitFor({ state: 'visible', timeout: 5000 });

      /* ---------------- 安全 ---------------- */
      panel = await switchTab(app, '安全');
      const pwdBlock = await blockByTitle(panel, '修改密码');
      const curInput = pwdBlock.locator('input[placeholder="当前密码"]');
      const nextInput = pwdBlock.locator('input[placeholder="6-128 位"]');
      const confirmInput = pwdBlock.locator('input[placeholder="再输入一次"]');
      const changeBtn = pwdBlock.getByRole('button', { name: '修改密码', exact: true });

      await curInput.fill(initPass);
      await nextInput.fill(newPass);
      await confirmInput.fill('Different-1');
      await changeBtn.click();
      await waitToast(page, '两次输入的新密码不一致');

      await nextInput.fill('123');
      await confirmInput.fill('123');
      await changeBtn.click();
      await waitToast(page, '新密码长度需为 6-128 位');

      await nextInput.fill(initPass);
      await confirmInput.fill(initPass);
      await changeBtn.click();
      await waitToast(page, '新密码不能与当前密码相同');

      await nextInput.fill(newPass);
      await confirmInput.fill(newPass);
      await changeBtn.click();
      await waitToast(page, '密码已修改，其它设备已退出登录');
      pass = newPass;
      const oldLogin = await new Api().post('/api/auth/login', { username, password: initPass }, { allowError: true });
      assert(oldLogin.status === 401, 'old password should fail, got ' + oldLogin.status);
      const uapi2 = new Api();
      await uapi2.login(username, pass);

      // 免密登录
      const remoteBlock = await blockByTitle(panel, '免密登录');
      const remoteSwitch = remoteBlock.locator('.n-switch');
      await remoteSwitch.click();
      await waitToast(page, '已关闭免密登录');
      await until(async () => (await uapi2.get('/api/users/me')).data.allowRemoteLogin === false, {
        label: 'allowRemoteLogin false',
      });
      await remoteSwitch.click();
      await waitToast(page, '已开启免密登录');
      await until(async () => (await uapi2.get('/api/users/me')).data.allowRemoteLogin === true, {
        label: 'allowRemoteLogin true',
      });

      // 登录设备：多创建几个会话
      for (let i = 0; i < 3; i++) {
        await new Api().login(username, pass);
      }
      const sessionCount = async () =>
        (await uapi2.get('/api/users/sessions')).data.items.length;
      const initialCount = await sessionCount();
      assert(initialCount >= 4, 'expected >= 4 sessions, got ' + initialCount);
      const sessionsBlock = await blockByTitle(panel, '登录设备');
      await sessionsBlock.getByRole('button', { name: '刷新', exact: true }).click();
      await until(async () => (await sessionsBlock.locator('.block-head .badge').innerText()).includes(`${initialCount} 台`), {
        label: 'session count badge',
      });
      assert((await sessionsBlock.locator('.session-row.current').count()) === 1, 'current session row shown');

      // 单行退出
      let otherRow = sessionsBlock.locator('.session-row:not(.current)').first();
      await otherRow.waitFor({ state: 'visible', timeout: 6000 });
      await otherRow.getByRole('button', { name: '退出', exact: true }).click();
      const singleDlg = warnDialog(page, '退出登录设备');
      await singleDlg.waitFor({ state: 'visible', timeout: 5000 });
      await singleDlg.getByRole('button', { name: '退出', exact: true }).click();
      await waitToast(page, '该设备已退出');
      await until(async () => (await sessionCount()) === initialCount - 1, { label: 'single session revoked' });

      // 多选退出
      otherRow = sessionsBlock.locator('.session-row:not(.current)').first();
      await otherRow.locator('.session-check-wrap .n-checkbox').click();
      const bar = win.locator('.selection-bar');
      await bar.waitFor({ state: 'visible', timeout: 5000 });
      assert((await bar.innerText()).includes('已选 1 台'), 'selection bar count: ' + (await bar.innerText()));
      await bar.getByRole('button', { name: '退出设备', exact: true }).click();
      const batchDlg = warnDialog(page, '退出登录设备');
      await batchDlg.waitFor({ state: 'visible', timeout: 5000 });
      await batchDlg.getByRole('button', { name: '退出设备', exact: true }).click();
      await waitToast(page, '已退出 1 台设备');
      await until(async () => (await sessionCount()) === initialCount - 2, {
        label: 'selected session revoked',
      });

      // 退出其他所有设备
      const remainOthers = (await sessionCount()) - 1;
      assert(remainOthers >= 1, 'should have other sessions to revoke, got ' + remainOthers);
      await sessionsBlock.getByRole('button', { name: '退出其他所有设备', exact: true }).click();
      const allDlg = warnDialog(page, '退出其他设备');
      await allDlg.waitFor({ state: 'visible', timeout: 5000 });
      await allDlg.getByRole('button', { name: '全部退出', exact: true }).click();
      await waitToast(page, `已退出 ${remainOthers} 台设备`);
      // 其他会话（包括测试用 API 会话）都已被退出，改用管理员接口核对
      await until(
        async () => (await t.api.get(`/api/admin/users/${userId}/sessions`)).data.items.length === 1,
        { label: 'other sessions revoked' },
      );
      await until(async () => (await sessionsBlock.locator('.session-row').count()) === 1, {
        label: 'ui shows only current session',
      });
      assert((await sessionsBlock.locator('.block-head .badge').innerText()).includes('1 台'), 'badge shows 1 台');
      assert(
        (await sessionsBlock.getByRole('button', { name: '退出其他所有设备', exact: true }).count()) === 0,
        'revoke-others button hidden when only current remains',
      );
      // 后续 API 核对需要重新登录（会创建新的会话）
      const uapi3 = new Api();
      await uapi3.login(username, pass);

      // Subsonic
      const subBlock = await blockByTitle(panel, 'Subsonic 音乐服务');
      await until(async () => (await subBlock.innerText()).includes('未启用'), { label: 'subsonic initial state' });
      await subBlock.getByRole('button', { name: '生成 Subsonic 密码', exact: true }).click();
      await waitToast(page, '已生成 Subsonic 密码，请立即复制');
      const subPwdInput = subBlock.locator('.inline input[readonly]');
      await subPwdInput.waitFor({ state: 'visible', timeout: 5000 });
      const subPw1 = await subPwdInput.inputValue();
      assert(subPw1.length >= 8, 'subsonic password generated, len=' + subPw1.length);
      const subText = await subBlock.innerText();
      const origin = new URL(BASE).origin;
      assert(subText.includes(origin) && subText.includes(`${origin}/rest`), 'subsonic urls shown');
      assert((await subBlock.locator('.grid').innerText()).includes(username), 'subsonic username shown');

      const subSwitch = subBlock.locator('.block-head .n-switch');
      await subSwitch.click();
      await waitToast(page, 'Subsonic 接口已停用');
      await until(async () => (await uapi3.get('/api/music/subsonic')).data.enabled === false, {
        label: 'subsonic disabled',
      });
      await subSwitch.click();
      await waitToast(page, 'Subsonic 接口已启用');
      await until(async () => (await uapi3.get('/api/music/subsonic')).data.enabled === true, {
        label: 'subsonic enabled',
      });

      await subBlock.getByRole('button', { name: '复制密码', exact: true }).click();
      await waitToast(page, '密码已复制');

      await subBlock.getByRole('button', { name: '重新生成密码', exact: true }).click();
      await confirmWarning(page, '重新生成 Subsonic 密码', '重新生成');
      await until(async () => (await subPwdInput.inputValue()) !== subPw1, {
        label: 'subsonic password rotated in UI',
      });
      const subPw2 = await subPwdInput.inputValue();
      assert(subPw2 && subPw2 !== subPw1, 'subsonic password changed');

      await subBlock.getByRole('button', { name: '删除凭据', exact: true }).click();
      await confirmWarning(page, '删除 Subsonic 凭据', '删除');
      await waitToast(page, 'Subsonic 凭据已删除');
      await subBlock.getByRole('button', { name: '生成 Subsonic 密码', exact: true }).waitFor({
        state: 'visible',
        timeout: 6000,
      });
      assert((await subBlock.locator('.block-head .badge').innerText()).includes('未启用'), 'subsonic badge reset');
      assert((await uapi3.get('/api/music/subsonic')).data.hasPassword === false, 'subsonic credentials removed');
      await t.shot('settings-user-security', page);
    } finally {
      await removeTempUser(t.api, userId);
    }
  });

  suite.test('设置：临时用户两步验证开启/登录/关闭与注销账号', async (t) => {
    const username = tempUsername('e2e_sec');
    const displayName = 'E2E 安全用户';
    const pass = 'InitPass-456';
    let userId = null;
    try {
      const created = await createTempUser(t.api, { username, displayName, password: pass });
      userId = created.id;
      const page = await t.page({
        creds: { username, password: pass },
        contextOptions: { permissions: CLIPBOARD },
      });
      const { app } = await openSettings(page);
      const panel = await switchTab(app, '安全');
      const twofaBlock = await blockByTitle(panel, '两步验证');
      const badge = twofaBlock.locator('.block-head .badge');
      await until(async () => (await badge.innerText()).includes('未开启'), { label: '2fa initially off' });

      // 空密码
      await twofaBlock.getByRole('button', { name: '开启两步验证', exact: true }).click();
      await waitToast(page, '请输入当前密码');

      // 开启 2FA
      const pwdInline = twofaBlock.locator('input[placeholder="当前密码"]');
      await pwdInline.fill(pass);
      await twofaBlock.getByRole('button', { name: '开启两步验证', exact: true }).click();
      const setup = twofaBlock.locator('.twofa-setup');
      await setup.waitFor({ state: 'visible', timeout: 8000 });
      await setup.locator('img[alt="两步验证二维码"]').waitFor({ state: 'visible' });
      const secret1 = (await setup.locator('code.secret').innerText()).trim();
      assert(secret1.length >= 16, 'totp secret shown: ' + secret1);
      await setup.locator('code.secret').click();
      await waitToast(page, '密钥已复制');

      await setup.locator('input[placeholder="6 位验证码"]').fill(totpCode(secret1));
      await setup.getByRole('button', { name: '确认开启', exact: true }).click();
      await waitToast(page, '两步验证已开启');
      await until(async () => (await badge.innerText()).includes('已开启'), { label: '2fa badge on' });
      await until(async () => (await t.api.get(`/api/admin/users?q=${username}`)).data.items[0]?.twoFactorEnabled === true, {
        label: '2fa enabled on server',
      });

      // 登录需要动态码
      const noCode = await new Api().post('/api/auth/login', { username, password: pass }, { allowError: true });
      assert(noCode.status === 401, 'login without 2fa code should fail, got ' + noCode.status);
      const codeLogin = await new Api().post(
        '/api/auth/login',
        { username, password: pass, code: totpCode(secret1) },
        { allowError: true },
      );
      assert(codeLogin.status === 200, 'login with 2fa code should succeed, got ' + codeLogin.status + ' ' + codeLogin.text.slice(0, 120));

      // 关闭 2FA
      await until(async () => (await twofaBlock.getByRole('button', { name: '关闭两步验证', exact: true }).count()) === 1, {
        label: 'disable 2fa button shown',
      });
      await twofaBlock.locator('input[placeholder="当前密码"]').fill(pass);
      await twofaBlock.locator('input[placeholder="6 位动态码或恢复码"]').fill(totpCode(secret1));
      await twofaBlock.getByRole('button', { name: '关闭两步验证', exact: true }).click();
      await waitToast(page, '两步验证已关闭，其它设备已退出登录');
      await until(async () => (await badge.innerText()).includes('未开启'), { label: '2fa badge off' });
      await until(async () => (await t.api.get(`/api/admin/users?q=${username}`)).data.items[0]?.twoFactorEnabled === false, {
        label: '2fa disabled on server',
      });
      const plainLogin = await new Api().post('/api/auth/login', { username, password: pass }, { allowError: true });
      assert(plainLogin.status === 200, 'login without code after disabling 2fa');

      // 再次开启 2FA，用于验证注销账号需要动态码
      await twofaBlock.locator('input[placeholder="当前密码"]').fill(pass);
      await twofaBlock.getByRole('button', { name: '开启两步验证', exact: true }).click();
      await setup.waitFor({ state: 'visible', timeout: 8000 });
      const secret2 = (await setup.locator('code.secret').innerText()).trim();
      assert(secret2.length >= 16, 'second totp secret shown');
      await setup.locator('input[placeholder="6 位验证码"]').fill(totpCode(secret2));
      await setup.getByRole('button', { name: '确认开启', exact: true }).click();
      await until(async () => (await badge.innerText()).includes('已开启'), { label: '2fa re-enabled badge' });
      await until(async () => (await t.api.get(`/api/admin/users?q=${username}`)).data.items[0]?.twoFactorEnabled === true, {
        label: '2fa re-enabled on server',
      });

      // 注销账号
      const danger = panel.locator('.block.danger-zone');
      await danger.getByRole('button', { name: '注销账号', exact: true }).click();
      const dlg = formDialog(page, '注销账号');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.getByRole('button', { name: '永久删除我的账号', exact: true }).waitFor({ state: 'visible' });

      // 空密码校验
      await dlg.getByRole('button', { name: '永久删除我的账号', exact: true }).click();
      await waitToast(page, '请输入当前密码');

      // 缺动态码校验
      await dlg.locator('input[placeholder="确认当前密码"]').fill(pass);
      await dlg.getByRole('button', { name: '永久删除我的账号', exact: true }).click();
      await waitToast(page, '请输入 6 位两步验证码');

      // 正确凭据注销
      await dlg.locator('input[placeholder="6 位验证码"]').fill(totpCode(secret2));
      await t.shot('delete-account-dialog', page);
      await dlg.getByRole('button', { name: '永久删除我的账号', exact: true }).click();
      await page.waitForURL(/\/login/, { timeout: 15000 });
      await page.getByPlaceholder('用户名').waitFor({ state: 'visible', timeout: 8000 });
      await until(async () => (await findAdminUser(t.api, username)) === null, {
        label: 'account deleted on server',
      });
      userId = null;
    } finally {
      await removeTempUser(t.api, userId);
    }
  });

  suite.test('设置：管理控制台概览/用户/日志/运行环境/系统设置/公开接口', async (t) => {
    const cfg0 = (await t.api.get('/api/admin/config')).data;
    const allowRegister0 = (await t.api.get('/api/system/settings')).data.allowRegister;
    const created = [];
    const ts = Date.now().toString(36);
    const uA = tempUsername('e2e_adm');
    const passA = 'UserPass-123';
    const batchPrefix = `e2e_b_${ts}_`;
    const uB1 = `${batchPrefix}1`;
    const uB2 = `${batchPrefix}2`;
    const uUI = tempUsername('e2e_ui');
    const track = (u) => {
      if (u?.id) created.push(u);
      return u;
    };
    const page = await t.page({ contextOptions: { permissions: CLIPBOARD } });
    try {
      track(await createTempUser(t.api, { username: uA, displayName: 'E2E 管理用户A', password: passA }));
      track(await createTempUser(t.api, { username: uB1, displayName: 'E2E 批处理1', password: 'BatchPass-123' }));
      track(await createTempUser(t.api, { username: uB2, displayName: 'E2E 批处理2', password: 'BatchPass-123' }));

      const { win, app } = await openSettings(page);
      await switchTab(app, '系统');
      const adminTabs = await app.locator('.admin-panel .admin-tabs button').allInnerTexts();
      assert(
        adminTabs.join(',') === '概览,用户,日志,运行环境,系统设置,公开接口',
        'admin tabs: ' + adminTabs.join(','),
      );

      /* ---------------- 概览 ---------------- */
      const overview = app.locator('.overview');
      await until(async () => (await overview.locator('.metric-card').count()) >= 7, {
        label: 'overview cards loaded',
        timeout: 10000,
      });
      const overviewText = await overview.innerText();
      for (const word of ['服务器', '用户与在线', '内容数据', '回收站', '任务与存储', '本次运行', '日志']) {
        assert(overviewText.includes(word), `overview shows panel ${word}`);
      }
      assert((await overview.locator('.columns .panel-card').count()) >= 4, 'overview panel cards');
      await t.shot('admin-overview', page);

      /* ---------------- 用户 ---------------- */
      await app.locator('.admin-tabs button').filter({ hasText: '用户' }).click();
      const users = app.locator('.users-admin');
      await users.locator('.user-row').first().waitFor({ state: 'visible', timeout: 10000 });
      assert(/共\s+\d+\s+人/.test(await users.locator('.summary').innerText()), 'users summary text');
      const searchInput = users.locator('.h-search__input');
      const rowByUsername = (name) => users.locator('.user-row').filter({ hasText: `@${name}` }).first();
      const searchUsers = async (q) => {
        await searchInput.fill(q);
        await searchInput.press('Enter');
        await sleep(400);
      };

      await searchUsers(uA);
      await until(async () => (await rowByUsername(uA).count()) === 1, { label: 'search finds uA' });
      let uaRow = rowByUsername(uA);
      await uaRow.waitFor({ state: 'visible', timeout: 6000 });
      const uaText = await uaRow.innerText();
      assert(uaText.includes('成员') && uaText.includes('启用') && uaText.includes('未开'), 'uA row badges: ' + uaText.slice(0, 100));
      assert((await users.locator('.user-row').count()) === 1, 'search filters to one row');

      // 重置密码
      await uaRow.locator('.row-actions button').filter({ hasText: '重置密码' }).click();
      let dlg = formDialog(page, `重置密码 · ${uA}`);
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      const pwdInputs = dlg.locator('input[type="password"]');
      await pwdInputs.nth(0).fill('ResetPass-123');
      await pwdInputs.nth(1).fill('ResetPass-123');
      await dlg.getByRole('button', { name: '重置', exact: true }).click();
      await waitToast(page, '密码已重置，该用户已退出所有会话');
      const passA2 = 'ResetPass-123';
      const oldA = await new Api().post('/api/auth/login', { username: uA, password: passA }, { allowError: true });
      assert(oldA.status === 401, 'old password fails after admin reset');
      const newA = await new Api().post('/api/auth/login', { username: uA, password: passA2 });
      assert(newA.status === 200, 'new password works after admin reset');

      // 停用 / 启用
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '停用' }).click();
      dlg = warnDialog(page, '停用用户');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '停用', exact: true }).click();
      await waitToast(page, '用户已停用');
      await until(async () => (await findAdminUser(t.api, uA))?.status === 'disabled', { label: 'uA disabled' });
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '启用' }).click();
      dlg = warnDialog(page, '启用用户');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '启用', exact: true }).click();
      await waitToast(page, '用户已启用');
      await until(async () => (await findAdminUser(t.api, uA))?.status === 'active', { label: 'uA enabled' });
      await new Api().login(uA, passA2);

      // 设为管理员 / 降为成员
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '设为管理员' }).click();
      dlg = warnDialog(page, '设为管理员');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '设为管理员', exact: true }).click();
      await waitToast(page, '已设为管理员');
      await until(async () => (await findAdminUser(t.api, uA))?.role === 'admin', { label: 'uA promoted' });
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '降为成员' }).click();
      dlg = warnDialog(page, '降为成员');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '降为成员', exact: true }).click();
      await waitToast(page, '已降为成员');
      await until(async () => (await findAdminUser(t.api, uA))?.role === 'member', { label: 'uA demoted' });
      await new Api().login(uA, passA2);

      // 重置 2FA
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '重置 2FA' }).click();
      dlg = warnDialog(page, '重置两步验证');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '重置', exact: true }).click();
      await waitToast(page, '两步验证已重置');
      await until(async () => (await findAdminUser(t.api, uA))?.twoFactorEnabled === false, {
        label: 'uA 2fa reset',
      });

      // 登录设备
      await new Api().login(uA, passA2);
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '登录设备' }).click();
      dlg = formDialog(page, `登录设备 · ${uA}`);
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.locator('.session-row').first().waitFor({ state: 'visible', timeout: 6000 });
      assert((await dlg.locator('.session-row').count()) >= 1, 'user sessions listed');
      await dlg.locator('.session-row').first().getByRole('button', { name: '下线', exact: true }).click();
      const forceDlg = warnDialog(page, '强制下线');
      await forceDlg.waitFor({ state: 'visible', timeout: 5000 });
      await forceDlg.getByRole('button', { name: '下线', exact: true }).click();
      await waitToast(page, '设备已下线');
      await until(
        async () => (await (await t.api.get(`/api/admin/users/${created[0].id}/sessions`)).data.items.length) === 0,
        { label: 'user sessions cleared', timeout: 8000 },
      );
      await dlg.getByRole('button', { name: '关闭', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });

      // 删除 uA
      await rowByUsername(uA).locator('.row-actions button').filter({ hasText: '删除' }).click();
      dlg = warnDialog(page, '永久删除用户');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '永久删除', exact: true }).click();
      await waitToast(page, '用户已删除');
      await until(async () => (await findAdminUser(t.api, uA)) === null, { label: 'uA deleted' });
      created[0].deleted = true;

      // 空搜索结果
      await searchUsers(`zzz_${ts}_nomatch`);
      await until(async () => (await users.innerText()).includes('没有匹配的用户'), {
        label: 'empty user search state',
        timeout: 8000,
      });
      await searchUsers('');
      await until(async () => (await users.locator('.user-row').count()) > 0, { label: 'user list restored' });

      // 添加用户（UI）
      await users.locator('.add-user-btn').click();
      dlg = formDialog(page, '添加用户');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.getByRole('button', { name: '创建', exact: true }).click();
      await waitToast(page, '请输入用户名');
      const addUserInput = dlg.locator('input[placeholder="字母、数字、下划线，2-32 位"]');
      await dlg.locator('.n-form-item').filter({ hasText: '昵称（可选）' }).locator('input').fill('UI创建用户');
      const addPwdInput = dlg.locator('.n-form-item').filter({ hasText: '初始密码' }).locator('input');
      await dlg.getByRole('button', { name: '生成随机密码', exact: true }).click();
      assert((await addPwdInput.inputValue()).length >= 8, 'random password generated');
      await addPwdInput.fill('UiPass-1234');
      await addUserInput.fill(uUI);
      await dlg.getByRole('button', { name: '创建', exact: true }).click();
      await waitToast(page, '用户已创建');
      const uiUser = await until(async () => findAdminUser(t.api, uUI), { label: 'UI user created on server' });
      created.push({ ...uiUser });
      await searchUsers(uUI);
      await until(async () => (await users.locator('.user-row').filter({ hasText: 'UI创建用户' }).count()) === 1, {
        label: 'UI created user row visible',
      });

      // 批量删除（两个用户）
      await searchUsers(batchPrefix);
      await until(async () => (await users.locator('.user-row').count()) === 2, {
        label: 'batch users found',
      });
      const batchRows = users.locator('.user-row');
      await batchRows.nth(0).locator('.select-cell .n-checkbox').click();
      await batchRows.nth(1).locator('.select-cell .n-checkbox').click();
      const bar = win.locator('.selection-bar');
      await bar.waitFor({ state: 'visible', timeout: 5000 });
      assert((await bar.innerText()).includes('已选 2 人'), 'batch selection bar: ' + (await bar.innerText()));
      await bar.getByRole('button', { name: '删除', exact: true }).click();
      dlg = warnDialog(page, '批量永久删除');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '永久删除', exact: true }).click();
      await waitToast(page, '已处理 2 个');
      await until(async () => {
        const r = await t.api.get(`/api/admin/users?q=${encodeURIComponent(batchPrefix)}&pageSize=50`);
        return (r.data.items || []).length === 0;
      }, { label: 'batch users deleted' });
      for (const u of created) if (u.username === uB1 || u.username === uB2) u.deleted = true;
      await searchUsers('');
      await t.shot('admin-users', page);

      /* ---------------- 日志 ---------------- */
      await app.locator('.admin-tabs button').filter({ hasText: '日志' }).click();
      const logs = app.locator('.logs-admin');
      await logs.locator('.stats').waitFor({ state: 'visible', timeout: 8000 });
      await until(async () => (await logs.locator('.log-row').count()) > 0 || (await logs.innerText()).includes('没有匹配的日志'), {
        label: 'logs loaded',
        timeout: 10000,
      });
      assert((await logs.locator('.stats').innerText()).includes('文件'), 'log stats visible');
      assert((await logs.locator('.footer').innerText()).includes('实时刷新中 · 3 秒'), 'logs auto refresh label');
      const logsIdle = async () =>
        until(async () => (await logs.locator('.h-search').getAttribute('aria-busy')) !== 'true', {
          label: 'logs loading idle',
        });
      await logsIdle();
      const logSearch = logs.locator('.h-search__input');
      await logSearch.fill(`zzz_no_log_${ts}`);
      await logSearch.press('Enter');
      await until(async () => (await logs.innerText()).includes('没有匹配的日志'), {
        label: 'empty log search state',
        timeout: 8000,
      });
      await logs.locator('.h-search__clear').click().catch(async () => {
        await logSearch.fill('');
        await logSearch.press('Enter');
      });
      await logsIdle();
      await until(async () => (await logs.locator('.log-row').count()) > 0, { label: 'logs restored' });

      // 仅错误
      await logs.locator('.chip').filter({ hasText: '仅错误' }).click();
      await sleep(600);
      await logsIdle();
      const errLevels = await logs.locator('.log-row .log-level').allInnerTexts();
      assert(
        errLevels.every((x) => /ERROR|FATAL/.test(x.trim())),
        'only error/fatal visible: ' + errLevels.slice(0, 6).join(','),
      );
      await logs.locator('.chip').filter({ hasText: '全部' }).click();
      await logsIdle();
      await until(async () => (await logs.locator('.log-row').count()) > 0, { label: 'all logs restored' });

      // 自动刷新开关
      const autoSwitch = logs.locator('.auto .n-switch');
      await autoSwitch.click();
      await until(async () => (await logs.locator('.footer').innerText()).includes('自动刷新已暂停'), {
        label: 'auto refresh paused',
      });
      await autoSwitch.click();
      await until(async () => (await logs.locator('.footer').innerText()).includes('实时刷新中 · 3 秒'), {
        label: 'auto refresh resumed',
      });
      await logs.locator('.refresh-btn').click();
      await sleep(300);
      await logsIdle();
      await logs.locator('.log-row').first().waitFor({ state: 'visible', timeout: 8000 });

      // 展开详情 + 原始 JSON
      const toggleRow = logs.locator('.log-row').filter({ has: page.locator('.log-toggle') }).first();
      if (await toggleRow.count()) {
        await toggleRow.locator('.log-toggle').click();
        const detail = logs.locator('.log-detail').first();
        await detail.waitFor({ state: 'visible', timeout: 5000 });
        assert((await detail.innerText()).includes('复制') && (await detail.innerText()).includes('原始 JSON'), 'log detail actions');
        await detail.locator('.detail-actions button').filter({ hasText: '原始 JSON' }).click();
        await logs.locator('.log-json').first().waitFor({ state: 'visible', timeout: 5000 });
        assert((await logs.locator('.log-json').first().innerText()).trim().startsWith('{'), 'raw log json shown');
      } else {
        throw new Error('no log row with expandable detail');
      }
      await t.shot('admin-logs', page);

      /* ---------------- 运行环境 ---------------- */
      await app.locator('.admin-tabs button').filter({ hasText: '运行环境' }).click();
      const runtime = app.locator('.runtime-page');
      await until(async () => {
        const t = await runtime.innerText().catch(() => '');
        return t.includes('运行时配置') && !t.includes('加载中');
      }, { label: 'runtime loaded', timeout: 10000 });
      const runtimeText = await runtime.innerText();
      for (const word of ['启动参数', 'Go 版本', 'PID', '数据目录', '运行时配置', 'Cookie Secure', 'Trust Proxy']) {
        assert(runtimeText.includes(word), `runtime shows ${word}`);
      }
      assert((await runtime.getByRole('button', { name: '重启服务', exact: true }).count()) === 1, 'restart button shown for superadmin');

      const runtimeCfgBlock = runtime.locator('section.block').filter({ hasText: '运行时配置' });
      const logLevelSelect = runtimeCfgBlock.locator('.h-select').first();
      const tempLevel = cfg0.runtime.logLevel === 'debug' ? 'warn' : 'debug';
      await clickSelect(page, logLevelSelect, tempLevel);
      await runtimeCfgBlock.getByRole('button', { name: '保存运行配置', exact: true }).click();
      await waitToast(page, '运行配置已保存，立即生效');
      await until(async () => (await t.api.get('/api/admin/config')).data.runtime.logLevel === tempLevel, {
        label: 'log level saved',
      });
      await clickSelect(page, logLevelSelect, cfg0.runtime.logLevel);
      await runtimeCfgBlock.getByRole('button', { name: '保存运行配置', exact: true }).click();
      await until(async () => (await t.api.get('/api/admin/config')).data.runtime.logLevel === cfg0.runtime.logLevel, {
        label: 'log level restored',
      });
      await t.shot('admin-runtime', page);

      /* ---------------- 系统设置 ---------------- */
      await app.locator('.admin-tabs button').filter({ hasText: '系统设置' }).click();
      const adminPanel = app.locator('.admin-panel');
      const sharesBlock = adminPanel
        .locator('article.block')
        .filter({ has: page.locator('h3', { hasText: /^分享$/ }) })
        .first();
      const sharesSave = sharesBlock.getByRole('button', { name: '保存', exact: true });
      await sharesSave.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => !(await sharesSave.isDisabled()), { label: 'admin config loaded' });
      const sysText = await adminPanel.innerText();
      for (const word of ['系统设置', '开放注册', '动态配置', '允许文件管理器访问配置目录（.haven）', '敏感字段加密密钥']) {
        assert(sysText.includes(word), `system settings shows ${word}`);
      }
      assert((await adminPanel.locator('.config-grid').count()) >= 10, 'config grids rendered');
      assert((await adminPanel.locator('textarea').count()) >= 2, 'custom head/body textareas');

      // 开放注册
      const registerRow = adminPanel.locator('article.row').filter({ has: page.locator('h3', { hasText: '开放注册' }) }).first();
      const registerSwitch = registerRow.locator('.n-switch');
      await registerSwitch.click();
      const expected1 = !allowRegister0;
      await waitToast(page, expected1 ? '已开放注册' : '已关闭注册');
      await until(async () => (await t.api.get('/api/system/settings')).data.allowRegister === expected1, {
        label: 'allowRegister toggled',
      });
      await registerSwitch.click();
      await waitToast(page, allowRegister0 ? '已开放注册' : '已关闭注册');
      await until(async () => (await t.api.get('/api/system/settings')).data.allowRegister === allowRegister0, {
        label: 'allowRegister restored',
      });

      // 动态配置保存与恢复（每月分享上限）
      const shareLabel = sharesBlock.locator('label.field').filter({ hasText: '每月分享上限（条）' }).first();
      const shareInput = shareLabel.locator('input');
      const share0 = cfg0.shares.monthlyLimit;
      const shareNew = share0 === 100 ? 101 : 100;
      await shareInput.fill(String(shareNew));
      await shareInput.press('Tab');
      await sharesSave.click();
      await waitToast(page, '分享配置已保存');
      await until(async () => (await t.api.get('/api/admin/config')).data.shares.monthlyLimit === shareNew, {
        label: 'shares monthly limit saved',
      });
      await shareInput.fill(String(share0));
      await shareInput.press('Tab');
      await sharesSave.click();
      await waitToast(page, '分享配置已保存');
      await until(async () => (await t.api.get('/api/admin/config')).data.shares.monthlyLimit === share0, {
        label: 'shares monthly limit restored',
      });

      // 安全弹窗取消：轮换密钥 / 清理未使用文件 / 整理存储空间
      await adminPanel.getByRole('button', { name: '轮换密钥', exact: true }).click();
      let safeDlg = warnDialog(page, '轮换敏感字段加密密钥');
      await safeDlg.waitFor({ state: 'visible', timeout: 5000 });
      await safeDlg.getByRole('button', { name: '取消', exact: true }).click();
      await safeDlg.waitFor({ state: 'hidden', timeout: 5000 });
      assert((await t.api.get('/api/admin/config')).data.secretKeyId === cfg0.secretKeyId, 'secret key not rotated');

      await adminPanel.getByRole('button', { name: '清理未使用的文件', exact: true }).click();
      safeDlg = warnDialog(page, '清理未使用的文件');
      await safeDlg.waitFor({ state: 'visible', timeout: 10000 });
      assert((await safeDlg.getByRole('button', { name: '开始清理', exact: true }).count()) === 1, 'cleanup confirm shown');
      await safeDlg.getByRole('button', { name: '取消', exact: true }).click();
      await safeDlg.waitFor({ state: 'hidden', timeout: 5000 });

      await adminPanel.getByRole('button', { name: '开始整理', exact: true }).click();
      safeDlg = warnDialog(page, '整理存储空间');
      await safeDlg.waitFor({ state: 'visible', timeout: 5000 });
      await safeDlg.getByRole('button', { name: '取消', exact: true }).click();
      await safeDlg.waitFor({ state: 'hidden', timeout: 5000 });
      await t.shot('admin-system-settings', page);

      /* ---------------- 公开接口 ---------------- */
      await app.locator('.admin-tabs button').filter({ hasText: '公开接口' }).click();
      const pub = app.locator('.public-api');
      await until(async () => (await pub.locator('section.block').count()) >= 3, {
        label: 'public api loaded',
        timeout: 8000,
      });
      const pubBlocks = pub.locator('section.block');
      const pubText = await pub.innerText();
      for (const word of ['公开接口', 'API Key', '接口参数', '随机壁纸', '网站图标', '允许匿名访问', '每分钟限流']) {
        assert(pubText.includes(word), `public api shows ${word}`);
      }
      assert((await pub.locator('.endpoint').count()) === 3, 'public api docs has 3 endpoints');

      // 保存设置：开启接口 + 匿名访问，再恢复
      const pubSettings = pubBlocks.nth(0);
      const pubEnabled = pubSettings.locator('.block-head .n-switch');
      const pubRows = pubSettings.locator('.rows label.row');
      const anonSwitch = pubRows.filter({ hasText: '允许匿名访问' }).locator('.n-switch');
      const pub0 = cfg0.publicApi;
      if (!pub0.enabled) {
        await pubEnabled.click();
        await until(async () => !(await anonSwitch.evaluate((el) => el.classList.contains('n-switch--disabled'))), {
          label: 'public api sub switches enabled',
        });
      }
      if (!pub0.allowAnonymous) await anonSwitch.click();
      await pubSettings.getByRole('button', { name: '保存设置', exact: true }).click();
      await waitToast(page, '公开接口设置已保存');
      await until(async () => {
        const c = (await t.api.get('/api/admin/config')).data.publicApi;
        return c.enabled === true && c.allowAnonymous === true;
      }, { label: 'public api enabled+anonymous saved' });

      await anonSwitch.click();
      await pubEnabled.click();
      await pubSettings.getByRole('button', { name: '保存设置', exact: true }).click();
      await until(async () => {
        const c = (await t.api.get('/api/admin/config')).data.publicApi;
        return (
          c.enabled === pub0.enabled &&
          c.allowAnonymous === pub0.allowAnonymous &&
          c.randomWallpaper === pub0.randomWallpaper &&
          c.favicon === pub0.favicon &&
          c.rateLimitPerMinute === pub0.rateLimitPerMinute
        );
      }, { label: 'public api settings restored', timeout: 8000 });

      // 生成 API Key 并复制
      const keyBlock = pubBlocks.nth(1);
      await keyBlock.locator('.block-head button').first().click();
      await waitToast(page, '新的 API Key 已生成，只显示这一次', 8000);
      const tokenInput = keyBlock.locator('.token input');
      await tokenInput.waitFor({ state: 'visible', timeout: 6000 });
      const token = await tokenInput.inputValue();
      assert(token.length > 16, 'API key token generated, len=' + token.length);
      t.shared.publicApiKey = token;
      const hasToken = (await t.api.get('/api/admin/config')).data.publicApi.hasToken;
      assert(hasToken === true, 'public api hasToken true after rotate');
      await keyBlock.locator('.token').getByRole('button', { name: '复制', exact: true }).click();
      await waitToast(page, 'API Key 已复制');
      await t.shot('admin-public-api', page);
    } finally {
      for (const u of created) {
        if (!u.deleted) await removeTempUser(t.api, u.id);
      }
      // 兜底恢复被测试改动的配置（正常路径已在 UI 中恢复）
      const cfgNow = (await t.api.get('/api/admin/config', undefined, { allowError: true }))?.data;
      if (cfgNow) {
        const patch = {};
        if (cfgNow.runtime?.logLevel !== cfg0.runtime.logLevel) {
          patch.runtime = { ...cfgNow.runtime, logLevel: cfg0.runtime.logLevel };
        }
        if (cfgNow.shares?.monthlyLimit !== cfg0.shares.monthlyLimit) {
          patch.shares = { monthlyLimit: cfg0.shares.monthlyLimit };
        }
        const pn = cfgNow.publicApi;
        const p0 = cfg0.publicApi;
        if (
          pn &&
          (pn.enabled !== p0.enabled ||
            pn.allowAnonymous !== p0.allowAnonymous ||
            pn.randomWallpaper !== p0.randomWallpaper ||
            pn.favicon !== p0.favicon ||
            pn.rateLimitPerMinute !== p0.rateLimitPerMinute)
        ) {
          patch.publicApi = {
            enabled: p0.enabled,
            allowAnonymous: p0.allowAnonymous,
            randomWallpaper: p0.randomWallpaper,
            favicon: p0.favicon,
            rateLimitPerMinute: p0.rateLimitPerMinute,
          };
        }
        if (Object.keys(patch).length) await t.api.put('/api/admin/config', patch, { allowError: true });
      }
      const sysNow = (await t.api.get('/api/system/settings', undefined, { allowError: true }))?.data;
      if (sysNow && sysNow.allowRegister !== allowRegister0) {
        await t.api.patch('/api/system/settings', { allowRegister: allowRegister0 }, { allowError: true });
      }
    }
  });
}
