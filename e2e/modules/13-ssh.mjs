import path from 'node:path';
import fs from 'node:fs';
import {
  E2E_ROOT,
  Api,
  gotoDesktop,
  openApp,
  sleep,
  until,
  assert,
  waitToast,
  ensureFixtures,
} from '../lib.mjs';

const SFTP_ROOT = path.join(E2E_ROOT, 'sftp-root');
const HOST_TITLE_PREFIX = 'E2E终端';

function outputPrefix() {
  return `E2E-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
}

function formDialog(page, title) {
  return page.locator('.n-modal').filter({ hasText: title }).last();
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

async function clickDropdown(page, label) {
  const opt = page.locator('.n-dropdown-option:visible').filter({ hasText: label }).first();
  await opt.waitFor({ state: 'visible', timeout: 5000 });
  await opt.click();
  await sleep(180);
}

async function openSsh(page) {
  await gotoDesktop(page);
  const win = await openApp(page, '终端');
  const app = win.locator('.ssh-app');
  await app.waitFor({ state: 'visible', timeout: 10000 });
  await app.locator('aside.sidebar .side-actions').waitFor({ state: 'visible', timeout: 6000 });
  // wait for tree loading to settle
  await until(async () => !(await app.locator('.tree').innerText()).includes('加载中'), {
    label: 'ssh tree loaded',
    timeout: 8000,
  }).catch(() => {});
  await sleep(250);
  return { win, app };
}

async function createHostInput(api, { title, host = '127.0.0.1', port = 2222, username = 'test', password = 'testpass', authType = 'password' }) {
  const res = await api.post('/api/ssh/hosts', {
    title,
    host,
    port,
    username,
    authType,
    password,
    groupId: null,
  });
  return res.data;
}

async function openHostTerminal(app, title, timeout = 15000) {
  const host = app.locator('.loose-host').filter({ hasText: title }).first();
  await host.waitFor({ state: 'visible', timeout: 8000 });
  await host.locator('.loose-text').click();
  const tab = app.locator('.tabs-bar .tab').filter({ hasText: title }).first();
  await tab.waitFor({ state: 'visible', timeout: 6000 });
  await until(async () => (await tab.locator('.status-dot.open').count()) === 1, {
    label: `terminal ${title} open`,
    timeout,
  });
  return tab;
}

async function readTerminalLog(page, app) {
  await app.locator('.command-bar button[title="查看终端日志"]').click();
  const panel = app.locator('.log-overlay .log-panel');
  await panel.waitFor({ state: 'visible', timeout: 5000 });
  const text = await panel.locator('.log-content').innerText();
  return { panel, text };
}

async function closeTerminalLog(app) {
  const panel = app.locator('.log-overlay .log-panel');
  await panel.locator('.log-head button[title="关闭"]').click();
  await panel.waitFor({ state: 'hidden', timeout: 5000 });
}

async function sendCommand(app, command) {
  const input = app.locator('.command-bar input[placeholder^="输入命令"]');
  await input.fill(command);
  await input.press('Enter');
  await sleep(300);
}

async function waitLogContains(page, app, text, timeout = 8000) {
  let last = '';
  await until(
    async () => {
      const { panel, text: log } = await readTerminalLog(page, app);
      last = log;
      if (log.includes(text)) {
        await closeTerminalLog(app);
        return true;
      }
      await closeTerminalLog(app);
      return false;
    },
    { label: `terminal log contains ${text}`, timeout, interval: 300 },
  );
  return last;
}

export default function register(suite) {
  suite.test('终端：分组/主机 CRUD、测试连接与错误凭据', async (t) => {
    const ts = outputPrefix();
    const groupName = `${HOST_TITLE_PREFIX}分组-${ts}`;
    const groupName2 = `${HOST_TITLE_PREFIX}分组改-${ts}`;
    const hostName = `${HOST_TITLE_PREFIX}主机-${ts}`;
    const hostName2 = `${HOST_TITLE_PREFIX}主机改-${ts}`;
    const badName = `${HOST_TITLE_PREFIX}错误主机-${ts}`;
    let groupId = null;
    let hostId = null;
    let badId = null;
    const page = await t.page({ contextOptions: { permissions: ['clipboard-read', 'clipboard-write'] } });
    try {
      const { app } = await openSsh(page);
      const sidebar = app.locator('aside.sidebar');

      // 新建分组（前端必填校验）
      await sidebar.locator('.side-actions button[title="新建分组"]').click();
      let dlg = formDialog(page, '新建分组');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '请输入分组名称');
      await dlg.locator('input[placeholder="生产环境"]').fill(groupName);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      const groupRow = sidebar.locator('.group-row').filter({ hasText: groupName }).first();
      await groupRow.waitFor({ state: 'visible', timeout: 6000 });
      const treeAfterGroup = (await t.api.get('/api/ssh/tree')).data;
      groupId = treeAfterGroup.groups.find((g) => g.name === groupName)?.id;
      assert(groupId, 'group created on server');

      // 分组内联重命名
      await groupRow.locator('.actions .action[title="更多"]').click();
      await clickDropdown(page, '重命名');
      const renameInput = sidebar.locator('.group-row input.rename');
      await renameInput.waitFor({ state: 'visible', timeout: 4000 });
      await renameInput.fill(groupName2);
      await renameInput.press('Enter');
      // 回车后打开重命名分组弹窗，修改名称并保存
      dlg = formDialog(page, '重命名分组');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.locator('input[placeholder="生产环境"]').fill(groupName2);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await sidebar.locator('.group-row').filter({ hasText: groupName2 }).first().waitFor({ state: 'visible', timeout: 5000 });
      await until(async () => {
        const tree = (await t.api.get('/api/ssh/tree')).data;
        return tree.groups.some((g) => g.id === groupId && g.name === groupName2);
      }, { label: 'group renamed on server' });

      // 新建主机：校验、测试连接、保存
      await sidebar.locator('.side-actions button[title="新建主机"]').click();
      dlg = formDialog(page, '新建 SSH 主机');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '请输入名称');
      await dlg.locator('input[placeholder="我的服务器"]').fill(hostName);
      await dlg.locator('input[placeholder="192.168.1.10 或 example.com"]').fill('127.0.0.1');
      await dlg.locator('input[placeholder="22"]').fill('2222');
      await dlg.locator('input[placeholder="root"]').fill('test');
      await dlg.locator('input[placeholder="SSH 登录密码"]').fill('testpass');
      await dlg.getByRole('button', { name: '测试连接', exact: true }).click();
      await waitToast(page, '连接成功', 10000);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '已添加');
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      const hostRow = sidebar.locator('.loose-host').filter({ hasText: hostName }).first();
      await hostRow.waitFor({ state: 'visible', timeout: 6000 });
      const treeAfterHost = (await t.api.get('/api/ssh/tree')).data;
      const createdHost = treeAfterHost.hosts.find((h) => h.title === hostName);
      assert(createdHost && createdHost.host === '127.0.0.1' && createdHost.port === 2222 && createdHost.username === 'test', 'host created on server');
      hostId = createdHost.id;

      // 打开主机终端并读取欢迎信息
      const tab = await openHostTerminal(app, hostName);
      await t.shot('ssh-terminal-open', page);
      await waitLogContains(page, app, 'fake-haven-ssh');

      // 编辑主机
      await hostRow.locator('.loose-actions button[title="更多"]').click();
      await clickDropdown(page, '编辑');
      dlg = formDialog(page, '编辑 SSH 主机');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      assert((await dlg.locator('input[placeholder="192.168.1.10 或 example.com"]').inputValue()) === '127.0.0.1', 'edit host prefilled host');
      assert((await dlg.locator('input[placeholder="22"]').inputValue()) === '2222', 'edit host prefilled port');
      assert((await dlg.locator('input[placeholder="root"]').inputValue()) === 'test', 'edit host prefilled username');
      assert((await dlg.locator('input[placeholder="SSH 登录密码"]').inputValue()) === 'testpass', 'edit host prefilled password');
      await dlg.locator('input[placeholder="我的服务器"]').fill(hostName2);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '已保存');
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await sidebar.locator('.loose-host').filter({ hasText: hostName2 }).first().waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => {
        const tree = (await t.api.get('/api/ssh/tree')).data;
        return tree.hosts.some((h) => h.id === hostId && h.title === hostName2);
      }, { label: 'host renamed on server' });

      // 删除主机：标签页一并关闭
      await sidebar.locator('.loose-host').filter({ hasText: hostName2 }).first().locator('.loose-actions button[title="更多"]').click();
      await clickDropdown(page, '删除主机');
      await confirmWarning(page, '删除主机', '删除');
      await until(async () => (await sidebar.locator('.loose-host').filter({ hasText: hostName2 }).count()) === 0, {
        label: 'host removed from tree',
      });
      await until(async () => (await app.locator('.tabs-bar .tab').count()) === 0, { label: 'terminal tab closed with host' });
      await until(async () => (await t.api.get('/api/ssh/tree')).data.hosts.every((h) => h.id !== hostId), {
        label: 'host deleted on server',
      });
      hostId = null;

      // 错误凭据：测试连接失败 + 打开终端错误态
      await sidebar.locator('.side-actions button[title="新建主机"]').click();
      dlg = formDialog(page, '新建 SSH 主机');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.locator('input[placeholder="我的服务器"]').fill(badName);
      await dlg.locator('input[placeholder="192.168.1.10 或 example.com"]').fill('127.0.0.1');
      await dlg.locator('input[placeholder="22"]').fill('2222');
      await dlg.locator('input[placeholder="root"]').fill('test');
      await dlg.locator('input[placeholder="SSH 登录密码"]').fill('wrongpass');
      await dlg.getByRole('button', { name: '测试连接', exact: true }).click();
      const errMsg = page.locator('.n-message').filter({ hasText: '连接失败' }).last();
      await errMsg.waitFor({ state: 'visible', timeout: 10000 });
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '已添加');
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      const badTree = (await t.api.get('/api/ssh/tree')).data;
      badId = badTree.hosts.find((h) => h.title === badName)?.id;
      assert(badId, 'bad host created');
      const badRow = sidebar.locator('.loose-host').filter({ hasText: badName }).first();
      await badRow.waitFor({ state: 'visible', timeout: 6000 });
      await badRow.locator('.loose-text').click();
      const overlay = app.locator('.overlay');
      await overlay.waitFor({ state: 'visible', timeout: 12000 });
      await until(async () => (await overlay.locator('.overlay-title').innerText()).includes('连接失败'), {
        label: 'bad terminal error overlay',
        timeout: 10000,
      });
      const errText = await overlay.innerText();
      assert(/连接失败|认证|handshake|unable to authenticate/i.test(errText), 'error overlay has reason: ' + errText.slice(0, 160));
      await t.shot('ssh-terminal-error', page);
      await overlay.getByRole('button', { name: '关闭标签', exact: true }).click();
      await confirmWarning(page, '关闭终端标签页', '关闭');
      await until(async () => (await app.locator('.tabs-bar .tab').count()) === 0, { label: 'error tab closed' });

      // 删除错误主机与分组
      await badRow.locator('.loose-actions button[title="更多"]').click();
      await clickDropdown(page, '删除主机');
      await confirmWarning(page, '删除主机', '删除');
      await until(async () => (await sidebar.locator('.loose-host').filter({ hasText: badName }).count()) === 0, {
        label: 'bad host removed',
      });
      badId = null;

      await sidebar.locator('.group-row').filter({ hasText: groupName2 }).first().locator('.actions .action[title="更多"]').click();
      await clickDropdown(page, '删除分组');
      await confirmWarning(page, '删除分组', '删除');
      await until(async () => (await sidebar.locator('.group-row').filter({ hasText: groupName2 }).count()) === 0, {
        label: 'group removed from tree',
      });
      await until(async () => (await t.api.get('/api/ssh/tree')).data.groups.every((g) => g.id !== groupId), {
        label: 'group deleted on server',
      });
      groupId = null;
      await t.shot('ssh-after-cleanup', page);
    } finally {
      for (const id of [hostId, badId]) {
        if (id) await t.api.del(`/api/ssh/hosts/${id}`, undefined, { allowError: true });
      }
      if (groupId) await t.api.del(`/api/ssh/groups/${groupId}`, undefined, { allowError: true });
    }
  });

  suite.test('终端：日志/历史/快捷键、快捷命令分组与命令', async (t) => {
    const ts = outputPrefix();
    const hostName = `${HOST_TITLE_PREFIX}快捷-${ts}`;
    const qGroup = `E2E快捷分组-${ts}`;
    const qTitle = `E2E快捷命令-${ts}`;
    const qText = `echo quick-${ts}`;
    let hostId = null;
    let qGroupId = null;
    const page = await t.page({ contextOptions: { permissions: ['clipboard-read', 'clipboard-write'] } });
    try {
      const host = await createHostInput(t.api, { title: hostName });
      hostId = host.id;
      const { app } = await openSsh(page);
      await openHostTerminal(app, hostName);

      // 终端日志面板与复制
      const { panel, text } = await readTerminalLog(page, app);
      assert(text.includes('fake-haven-ssh') && text.includes('test@haven-test-ssh'), 'terminal log shows shell banner/prompt');
      await panel.getByRole('button', { name: '复制全部', exact: true }).click();
      await waitToast(page, '终端日志已复制');
      await closeTerminalLog(app);

      // 发送命令（从服务端命令输出验证）
      await sendCommand(app, 'cat hello.txt');
      await waitLogContains(page, app, 'hello from fake sftp');

      // 历史命令面板
      const historyBtn = app.locator('.command-bar button[title="历史命令"]');
      await until(async () => !(await historyBtn.isDisabled()), { label: 'history enabled after command' });
      await historyBtn.click();
      const historyPanel = app.locator('.history-panel');
      await historyPanel.waitFor({ state: 'visible', timeout: 5000 });
      const historyText = await historyPanel.innerText();
      assert(historyText.includes('cat hello.txt'), 'history shows sent command');

      // 历史命令搜索：大小写不敏感过滤与无匹配提示
      const historySearch = historyPanel.locator('input[placeholder="搜索历史命令"]');
      await historySearch.fill('HELLO');
      await until(
        async () => {
          const items = await historyPanel.locator('.history-item').allInnerTexts();
          return items.length > 0 && items.every((item) => item.toLowerCase().includes('hello'));
        },
        { label: 'history filtered by search' },
      );
      await historySearch.fill('no-such-history-command');
      await until(async () => (await historyPanel.locator('.history-item').count()) === 0, {
        label: 'history search no match',
      });
      assert(
        (await historyPanel.locator('.history-empty').innerText()).includes('没有匹配的历史命令'),
        'history shows empty search hint',
      );
      await historySearch.fill('hello');
      await historyPanel.locator('.history-item').filter({ hasText: 'cat hello.txt' }).first().click();
      const cmdInput = app.locator('.command-bar input[placeholder^="输入命令"]');
      assert((await cmdInput.inputValue()) === 'cat hello.txt', 'history item fills command input');
      await historyBtn.click();
      assert(
        (await historyPanel.locator('input[placeholder="搜索历史命令"]').inputValue()) === '',
        'history search resets after reopening',
      );
      await historyPanel.locator('.history-item').first().click();
      await app.locator('.command-bar button[title="清空"]').click();
      assert((await cmdInput.inputValue()) === '', 'clear command input');

      // 快捷键与全宽/快捷命令栏切换
      const keys = await app.locator('.shortcut-keys .key-btn').allInnerTexts();
      for (const label of ['Tab', 'Ctrl', 'Alt', 'Esc']) {
        assert(keys.some((k) => k.trim() === label), `shortcut key ${label} present`);
      }
      for (const title of ['上', '下', '左', '右']) {
        assert((await app.locator(`.shortcut-keys .key-btn[title="${title}"]`).count()) === 1, `arrow key ${title} present`);
      }
      await app.locator('.command-bar button[title="全宽模式"]').click();
      await until(async () => (await app.getAttribute('class')).includes('full-width'), { label: 'full width on' });
      await app.locator('.command-bar button[title="全宽模式"]').click();
      await until(async () => !(await app.getAttribute('class')).includes('full-width'), { label: 'full width off' });
      await app.locator('.command-bar button[aria-label="切换快捷命令"]').click();
      await until(async () => (await app.getAttribute('class')).includes('full-height'), { label: 'full height on' });
      await app.locator('.command-bar button[aria-label="切换快捷命令"]').click();
      await until(async () => !(await app.getAttribute('class')).includes('full-height'), { label: 'full height off' });

      // 快捷命令：新建分组 -> 添加命令（自动回车）-> 点击发送到终端
      const quickBar = app.locator('.quick-bar');
      await quickBar.locator('.quick-groups .group-add').click();
      let dlg = formDialog(page, '新建快捷命令分组');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.locator('input[placeholder="分组名称"]').fill(qGroup);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      const groupBtn = quickBar.locator('.quick-group').filter({ hasText: qGroup }).first();
      await groupBtn.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await groupBtn.getAttribute('class')).includes('active'), { label: 'new quick group active' });
      const quickData = (await t.api.get('/api/ssh/quick')).data.groups;
      qGroupId = quickData.find((g) => g.title === qGroup)?.id;
      assert(qGroupId, 'quick group created on server');

      await quickBar.locator('.command-add').click();
      dlg = formDialog(page, '添加快捷命令');
      await dlg.waitFor({ state: 'visible', timeout: 6000 });
      await dlg.locator('input[placeholder="查看负载"]').fill(qTitle);
      await dlg.locator('textarea[placeholder="uptime"]').fill(qText);
      const enterSwitch = dlg.locator('.enter-switch .n-switch');
      await enterSwitch.click();
      await until(async () => (await enterSwitch.getAttribute('class')).includes('n-switch--active'), {
        label: 'auto enter switch on',
      });
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      const cmdItem = quickBar.locator('.quick-command').filter({ hasText: qTitle }).first();
      await cmdItem.waitFor({ state: 'visible', timeout: 6000 });
      await cmdItem.locator('.command-title').click();
      await waitLogContains(page, app, `quick-${ts}`, 10000);
      await t.shot('ssh-quick-command', page);

      // 删除快捷命令分组（级联删除命令）
      await groupBtn.locator('.group-menu').click();
      await clickDropdown(page, '删除分组');
      await confirmWarning(page, '删除快捷命令分组', '删除');
      await until(async () => (await quickBar.locator('.quick-group').filter({ hasText: qGroup }).count()) === 0, {
        label: 'quick group removed',
      });
      await until(async () => {
        const groups = (await t.api.get('/api/ssh/quick')).data.groups;
        return groups.every((g) => g.id !== qGroupId);
      }, { label: 'quick group deleted on server' });
      qGroupId = null;

      // 关闭终端标签（确认弹窗）
      await app.locator('.tabs-bar .tab .tab-close').first().click();
      await confirmWarning(page, '关闭终端标签页', '关闭');
      await until(async () => (await app.locator('.tabs-bar .tab').count()) === 0, { label: 'terminal tab closed' });
    } finally {
      if (hostId) await t.api.del(`/api/ssh/hosts/${hostId}`, undefined, { allowError: true });
      if (qGroupId) await t.api.del(`/api/ssh/quick/groups/${qGroupId}`, undefined, { allowError: true });
    }
  });

  suite.test('SFTP：浏览/上传/新建/编辑/重命名/复制/下载/搜索/删除', async (t) => {
    const fixtures = ensureFixtures();
    const ts = outputPrefix();
    const hostName = `${HOST_TITLE_PREFIX}SFTP-${ts}`;
    const dirName = `e2e-dir-${ts}`;
    const fileName = `e2e-file-${ts}.txt`;
    const fileName2 = `e2e-renamed-${ts}.txt`;
    const uploadName = `e2e-upload-${ts}.txt`;
    let hostId = null;
    // 独立上传文件名，避免和旧文件冲突
    const uploadPath = path.join(path.dirname(fixtures.txtPath), uploadName);
    fs.writeFileSync(uploadPath, `haven e2e sftp upload ${ts}\n`);
    const cleanupDisk = () => {
      for (const rel of [
        dirName,
        fileName,
        fileName2,
        uploadName,
        path.join('docs', fileName2),
      ]) {
        try {
          fs.rmSync(path.join(SFTP_ROOT, rel), { recursive: true, force: true });
        } catch {}
      }
      for (const name of fs.readdirSync(SFTP_ROOT)) {
        if (name.startsWith('e2e-') && name.includes(ts)) {
          try {
            fs.rmSync(path.join(SFTP_ROOT, name), { recursive: true, force: true });
          } catch {}
        }
      }
    };
    const page = await t.page({ contextOptions: { permissions: ['clipboard-read', 'clipboard-write'] } });
    try {
      cleanupDisk();
      const host = await createHostInput(t.api, { title: hostName });
      hostId = host.id;
      const { win, app } = await openSsh(page);
      await openHostTerminal(app, hostName);

      // 打开文件管理
      await app.locator('.command-bar button[title="文件管理"]').click();
      const fm = win.locator('.fm-panel');
      await fm.waitFor({ state: 'visible', timeout: 10000 });
      assert((await fm.locator('.fm-title').innerText()).includes('文件管理') && (await fm.locator('.fm-title').innerText()).includes(hostName), 'file manager title');
      const rows = fm.locator('.fm-list .list-row');
      const rowNames = async () => (await rows.locator('.row-name-text').allInnerTexts()).map((x) => x.trim());
      const rowByName = (name) => rows.filter({ has: page.locator('.row-name-text', { hasText: name }) }).first();
      await until(async () => (await rowNames()).includes('hello.txt') && (await rowNames()).includes('docs'), {
        label: 'sftp root listing',
        timeout: 10000,
      });
      assert((await fm.locator('.path-text').innerText()).trim() === '/', 'starts at root');

      // 浏览目录并查看 readme.md
      await rowByName('docs').locator('.name-col').click();
      await until(async () => (await rowNames()).includes('readme.md'), { label: 'docs dir listing', timeout: 8000 });
      assert((await fm.locator('.path-text').innerText()).trim() === '/docs', 'inside /docs');
      await rowByName('readme.md').locator('.name-col').click();
      const editor = fm.locator('.fm-editor-overlay .editor');
      await editor.waitFor({ state: 'visible', timeout: 8000 });
      await until(async () => (await editor.locator('.cm-content').innerText()).includes('fake sftp docs'), {
        label: 'readme content loaded',
      });
      await editor.locator('.close-btn').click();
      await editor.waitFor({ state: 'hidden', timeout: 5000 });
      await fm.locator('button[title="上一级"]').click();
      await until(async () => (await rowNames()).includes('hello.txt'), { label: 'back to root', timeout: 8000 });

      // 下载 hello.txt
      await rowByName('hello.txt').locator('button[title="更多操作"]').click();
      const downloadPromise = page.waitForEvent('download', { timeout: 8000 }).catch(() => null);
      await clickDropdown(page, '下载');
      const download = await downloadPromise;
      assert(download && download.suggestedFilename() === 'hello.txt', 'download triggered for hello.txt: ' + (download?.suggestedFilename() || 'none'));

      // 新建目录
      await fm.locator('button[title="新建目录"]').click();
      let dlg = formDialog(page, '新建目录');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await waitToast(page, '请输入名称');
      await dlg.locator('input[placeholder="目录名称"]').fill(dirName);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => (await rowNames()).includes(dirName), { label: 'new dir listed', timeout: 8000 });
      assert(fs.existsSync(path.join(SFTP_ROOT, dirName)) && fs.statSync(path.join(SFTP_ROOT, dirName)).isDirectory(), 'new dir on disk');

      // 新建文件
      await fm.locator('button[title="新建文件"]').click();
      dlg = formDialog(page, '新建文件');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.locator('input[placeholder="文件名称"]').fill(fileName);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => (await rowNames()).includes(fileName), { label: 'new file listed', timeout: 8000 });
      assert(fs.existsSync(path.join(SFTP_ROOT, fileName)), 'new file on disk');

      // 编辑并保存
      await rowByName(fileName).locator('.name-col').click();
      await editor.waitFor({ state: 'visible', timeout: 8000 });
      const content = `hello e2e sftp ${ts}\nsecond line`;
      const cm = editor.locator('.cm-content');
      await cm.click();
      await page.keyboard.press('Control+A');
      await page.keyboard.insertText(content);
      await until(async () => (await editor.locator('.head-actions .status').innerText()).includes('未保存'), {
        label: 'editor dirty',
      });
      await editor.locator('.save-btn').click();
      await waitToast(page, '已保存');
      await until(async () => (await editor.locator('.head-actions .status').innerText()).includes('已保存'), {
        label: 'editor saved',
      });
      await editor.locator('.close-btn').click();
      await editor.waitFor({ state: 'hidden', timeout: 5000 });
      assert(fs.readFileSync(path.join(SFTP_ROOT, fileName), 'utf8') === content, 'edited content persisted on disk');

      // 上传选项弹窗包含文件和文件夹入口、重名策略
      await fm.locator('button[title="上传"]').click();
      dlg = formDialog(page, '上传选项');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      const uploadDlgText = await dlg.innerText();
      assert(uploadDlgText.includes('上传文件') && uploadDlgText.includes('上传文件夹'), 'upload dialog has file and folder choices');
      assert(uploadDlgText.includes('重名时'), 'upload dialog has conflict option');
      await page.keyboard.press('Escape');
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });

      // 上传文件
      await fm.locator('input[type=file]:not([webkitdirectory])').setInputFiles(uploadPath);
      await waitToast(page, '已上传 1 个文件', 12000);
      await until(async () => (await rowNames()).includes(uploadName), { label: 'uploaded file listed', timeout: 8000 });
      assert(fs.existsSync(path.join(SFTP_ROOT, uploadName)) && fs.readFileSync(path.join(SFTP_ROOT, uploadName), 'utf8').includes(ts), 'uploaded file on disk');

      // 重命名
      await rowByName(fileName).locator('button[title="更多操作"]').click();
      await clickDropdown(page, '重命名');
      dlg = formDialog(page, '重命名');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      const nameInput = dlg.locator('input[placeholder="文件名称"]');
      assert((await nameInput.inputValue()) === fileName, 'rename prefilled');
      await nameInput.fill(fileName2);
      await dlg.getByRole('button', { name: '保存', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => (await rowNames()).includes(fileName2) && !(await rowNames()).includes(fileName), {
        label: 'renamed file listed',
        timeout: 8000,
      });
      assert(fs.existsSync(path.join(SFTP_ROOT, fileName2)) && !fs.existsSync(path.join(SFTP_ROOT, fileName)), 'rename applied on disk');

      // 复制到 /docs（剪贴板 + 粘贴）
      await rowByName(fileName2).locator('button[title="更多操作"]').click();
      await clickDropdown(page, '复制');
      await waitToast(page, '已复制到剪贴板');
      await rowByName('docs').locator('.name-col').click();
      await until(async () => (await rowNames()).includes('readme.md'), { label: 'docs listing for paste', timeout: 8000 });
      await fm.locator('.fm-actions button[title="粘贴"]').click();
      await confirmWarning(page, '粘贴副本', '粘贴');
      await until(async () => (await rowNames()).includes(fileName2), { label: 'copied file listed in docs', timeout: 10000 });
      await until(async () => fs.existsSync(path.join(SFTP_ROOT, 'docs', fileName2)), { label: 'copied file on disk' });

      // 删除 docs 里的复制品
      await rowByName(fileName2).locator('button[title="更多操作"]').click();
      await clickDropdown(page, '删除');
      await confirmWarning(page, '删除文件', '删除');
      await until(async () => !(await rowNames()).includes(fileName2), { label: 'copied file deleted', timeout: 8000 });
      assert(!fs.existsSync(path.join(SFTP_ROOT, 'docs', fileName2)), 'copied file removed from disk');
      await fm.locator('button[title="上一级"]').click();
      await until(async () => (await rowNames()).includes('hello.txt'), { label: 'back to root again', timeout: 8000 });

      // 权限 / 所属：勾选可写并提交任务
      await rowByName('hello.txt').locator('button[title="更多操作"]').click();
      await clickDropdown(page, '权限 / 所属');
      dlg = formDialog(page, '权限与所属');
      await dlg.waitFor({ state: 'visible', timeout: 5000 });
      await dlg.locator('.perm-editor .perm-cell').nth(1).click();
      await dlg.getByRole('button', { name: '保存权限', exact: true }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 5000 });
      await waitToast(page, '已开始设置权限');

      // 搜索过滤当前目录
      await fm.locator('.fm-actions button[title="搜索"]').click();
      const searchInput = fm.locator('.fm-subbar input.h-search__input');
      await searchInput.waitFor({ state: 'visible', timeout: 4000 });
      await searchInput.fill(fileName2);
      await until(async () => {
        const names = await rowNames();
        return names.includes(fileName2) && !names.includes('hello.txt');
      }, { label: 'search filters rows', timeout: 5000 });
      await fm.locator('.fm-subbar button[title="收起搜索"]').click();
      await until(async () => (await rowNames()).includes('hello.txt'), { label: 'search cleared', timeout: 5000 });

      // 多选批量删除：上传文件 + 重命名后的文件
      const sel1 = rowByName(uploadName).locator('input.selection-check__input');
      const sel2 = rowByName(fileName2).locator('input.selection-check__input');
      await sel1.click({ force: true });
      await sel2.click({ force: true });
      const bar = win.locator('.selection-bar');
      await bar.waitFor({ state: 'visible', timeout: 5000 });
      assert((await bar.innerText()).includes('已选 2 项'), 'selection bar shows 2 items: ' + (await bar.innerText()));
      await bar.getByRole('button', { name: '删除', exact: true }).click();
      await confirmWarning(page, '批量删除', '删除');
      await bar.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => {
        const names = await rowNames();
        return !names.includes(uploadName) && !names.includes(fileName2);
      }, { label: 'batch files deleted', timeout: 8000 });
      assert(!fs.existsSync(path.join(SFTP_ROOT, uploadName)) && !fs.existsSync(path.join(SFTP_ROOT, fileName2)), 'batch files removed from disk');

      // 删除新建目录
      await rowByName(dirName).locator('button[title="更多操作"]').click();
      await clickDropdown(page, '删除');
      await confirmWarning(page, '删除文件', '删除');
      await until(async () => !(await rowNames()).includes(dirName), { label: 'dir deleted', timeout: 8000 });
      assert(!fs.existsSync(path.join(SFTP_ROOT, dirName)), 'dir removed from disk');

      await t.shot('sftp-file-manager', page);
      await fm.locator('.fm-close').click();
      await fm.waitFor({ state: 'hidden', timeout: 5000 });
    } finally {
      if (hostId) await t.api.del(`/api/ssh/hosts/${hostId}`, undefined, { allowError: true });
      cleanupDisk();
      try {
        fs.rmSync(uploadPath, { force: true });
      } catch {}
    }
  });
}
