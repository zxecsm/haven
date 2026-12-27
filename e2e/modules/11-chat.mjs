import path from 'node:path';
import fs from 'node:fs';
import {
  ADMIN,
  DEMO_USER,
  Api,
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

const DEMO_PASS = 'demo-pass-1234';
const ADMIN2 = { username: 'demo_admin_001', password: DEMO_PASS };
const ADMIN2_ID = '01MATZSWK8NR2ZMBCX9Q1WHNPT';

async function convs(api) {
  return (await api.get('/api/chat/conversations?pageSize=200')).data.items || [];
}
async function messages(api, convId) {
  return (await api.get(`/api/chat/conversations/${convId}/messages?limit=100`)).data.items || [];
}
async function peerIdByName(api, displayName) {
  const c = (await convs(api)).find((x) => x.type === 'direct' && x.displayName === displayName);
  if (!c) throw new Error('peer not found: ' + displayName);
  return c.peerId;
}
async function closeNotifPanel(page) {
  await sleep(350);
  const backdrop = page.locator('.notif-backdrop');
  if (await backdrop.isVisible().catch(() => false)) {
    await backdrop.click({ position: { x: 5, y: 5 } }).catch(() => {});
    await page.locator('.notif-layer').waitFor({ state: 'hidden', timeout: 3000 }).catch(() => {});
  }
}
async function openChat(page) {
  await gotoDesktop(page);
  const win = await openApp(page, '聊天');
  const app = win.locator('.chat-app');
  await app.locator('.contacts .contact').first().waitFor({ state: 'visible', timeout: 15000 });
  await closeNotifPanel(page);
  await sleep(250);
  return { win, app };
}
async function clickDropdown(page, label) {
  const opt = page.locator('.n-dropdown-option:visible').filter({ hasText: label }).last();
  await opt.waitFor({ state: 'visible', timeout: 5000 });
  await opt.click();
  await sleep(200);
}
async function openMsgMenu(row) {
  await row.hover().catch(() => {});
  await row.locator('.msg-more').click({ force: true });
}
async function confirmDialog(page, text) {
  const dlg = page.locator('.n-dialog').filter({ hasText: text }).last();
  await dlg.waitFor({ state: 'visible', timeout: 5000 });
  return dlg;
}
async function sendChat(page, app, text) {
  const ta = app.locator('.composer textarea');
  await ta.fill(text);
  await app.locator('.send-btn').click();
}
/** 侧栏会话很多时新群会被虚拟列表排到视口外，用会话搜索定位并点开 */
async function selectContactBySearch(page, app, name, label = 'contact') {
  const cs = app.locator('.contact-search input.h-search__input');
  await cs.fill(name);
  await cs.press('Enter');
  await until(
    async () => (await app.locator('.contacts .contact').filter({ hasText: name }).count()) > 0,
    { label: `search list shows ${label}`, timeout: 8000 },
  );
  await app.locator('.contacts .contact').filter({ hasText: name }).first().click();
  await until(
    async () => (await app.locator('.chat-head .head-name').innerText()).includes(name),
    { label: `header shows ${label}`, timeout: 6000 },
  );
}

export default function register(suite) {
  suite.test('聊天：会话/消息视图、搜索、好友面板发申请并撤回', async (t) => {
    const page = await t.page();
    const { app } = await openChat(page);

    // 默认选中「文件传输助手」并显示历史消息
    await until(
      async () => (await app.locator('.contacts .contact.active').innerText()).includes('文件传输助手'),
      { label: 'self contact active by default', timeout: 8000 },
    );
    await until(
      async () => (await app.locator('.chat-head .head-name').innerText()).includes('文件传输助手'),
      { label: 'header shows self', timeout: 6000 },
    );
    await until(
      async () => (await app.locator('.messages').innerText()).includes('测试数据文件传输助手消息'),
      { label: 'self history rendered', timeout: 8000 },
    );

    // 切换到种子好友会话
    await app.locator('.contacts .contact').filter({ hasText: '测试数据好友 001' }).first().click();
    await until(
      async () => (await app.locator('.chat-head .head-name').innerText()).includes('测试数据好友 001'),
      { label: 'header shows friend 001', timeout: 6000 },
    );
    await until(
      async () => (await app.locator('.messages').innerText()).includes('测试数据消息 #1-1'),
      { label: 'friend history rendered', timeout: 8000 },
    );
    assert((await app.locator('.messages .msg-row .bubble .text').count()) >= 1, 'message bubbles render');
    await t.shot('chat-friend-history', page);

    // 好友资料卡
    await app.locator('.chat-head .head-main').click();
    const profile = dialogByTitle(page, '好友信息');
    await profile.waitFor({ state: 'visible', timeout: 6000 });
    await until(async () => (await profile.innerText()).includes('已是好友'), {
      label: 'profile relation label',
      timeout: 6000,
    });
    assert((await profile.innerText()).includes('测试数据好友 001'), 'profile shows friend name');
    await profile.getByRole('button', { name: '发消息', exact: true }).click();
    await profile.waitFor({ state: 'hidden', timeout: 5000 });

    // 消息搜索
    await app.locator('.contacts .contact').filter({ hasText: '测试数据群聊 001' }).first().click();
    await until(
      async () => (await app.locator('.chat-head .head-name').innerText()).includes('测试数据群聊 001'),
      { label: 'header shows seed group', timeout: 6000 },
    );
    await app.locator('.chat-head button[title="更多操作"]').click();
    await clickDropdown(page, '搜索消息');
    const searchBar = app.locator('.search-bar');
    await searchBar.waitFor({ state: 'visible', timeout: 5000 });
    const searchInput = searchBar.locator('.search-field input.h-search__input');
    await searchInput.fill('测试数据群消息');
    await searchInput.press('Enter');
    await until(async () => (await app.locator('.search-results .search-item').count()) > 0, {
      label: 'message search results appear',
      timeout: 8000,
    });
    assert(
      (await app.locator('.search-summary').innerText()).includes('已加载'),
      'search summary shows loaded count',
    );
    assert(
      (await app.locator('.search-results .search-item').first().innerText()).includes('测试数据群消息'),
      'search result matches keyword',
    );
    await t.shot('chat-message-search', page);
    await app.locator('.search-results').getByRole('button', { name: '返回聊天', exact: true }).click();
    await app.locator('.messages').waitFor({ state: 'visible', timeout: 5000 });
    const closeSearch = app.locator('.search-bar button[title="关闭搜索"]');
    if (await closeSearch.count()) await closeSearch.click();
    await app.locator('.search-bar').waitFor({ state: 'hidden', timeout: 4000 });

    // 会话搜索：命中 / 无结果 / 清空恢复
    const cs = app.locator('.contact-search .h-search__input');
    await cs.fill('测试数据群聊 002');
    await cs.press('Enter');
    await until(
      async () => {
        const rows = app.locator('.contacts .contact');
        return (await rows.count()) === 1 && (await rows.first().innerText()).includes('测试数据群聊 002');
      },
      { label: 'contact search filters to one result', timeout: 6000 },
    );
    await cs.fill('zzz-no-such-conv-' + Date.now());
    await cs.press('Enter');
    await until(
      async () => (await app.locator('.contacts .cat-empty').innerText().catch(() => '')).includes('没有找到会话'),
      { label: 'contact search empty state', timeout: 6000 },
    );
    await app.locator('.contact-search .h-search__clear').click();
    await until(async () => (await app.locator('.contacts .contact').count()) >= 5, {
      label: 'contact search cleared restores list',
      timeout: 8000,
    });

    // 好友面板：已收到的申请 + 发申请并撤回
    await app.locator('button.head-btn[title="添加朋友"]').click();
    const overlay = page.locator('.friend-overlay');
    const panel = overlay.locator('.friend-panel');
    await panel.waitFor({ state: 'visible', timeout: 6000 });
    await until(async () => (await panel.locator('.user-row').count()) > 0, {
      label: 'friend search list loaded',
      timeout: 8000,
    });
    const addInput = panel.locator('.add-search input');
    await addInput.fill('demo_stranger_001');
    await addInput.press('Enter');
    await until(
      async () => {
        const row = panel.locator('.user-row').filter({ hasText: 'demo_stranger_001' }).first();
        return (await row.count()) > 0 && (await row.innerText()).includes('测试数据搜索用户 001');
      },
      { label: 'search shows demo_stranger_001', timeout: 8000 },
    );
    const strangerRow = panel.locator('.user-row').filter({ hasText: 'demo_stranger_001' }).first();
    assert(
      (await strangerRow.locator('button.action').innerText()).trim().includes('同意'),
      'incoming stranger relation shows 同意: ' + (await strangerRow.locator('button.action').innerText()),
    );

    // 新的朋友标签：种子收到的申请 + 发出的申请
    await panel.locator('.tabs button').filter({ hasText: '新的朋友' }).click();
    await until(
      async () => {
        const titles = await panel.locator('.section-title').allInnerTexts();
        return titles.some((x) => x.includes('收到的申请')) && (await panel.locator('.user-row').count()) > 0;
      },
      { label: 'requests tab lists incoming', timeout: 8000 },
    );
    assert(
      (await panel.innerText()).includes('请求添加你为朋友'),
      'incoming request description visible',
    );

    // 搜索 demo_admin_001 发送好友申请
    await panel.locator('.tabs button').filter({ hasText: '添加朋友' }).click();
    await panel.locator('.add-search input').fill('demo_admin_001');
    await panel.locator('.add-search input').press('Enter');
    await until(
      async () => (await panel.locator('.user-row').filter({ hasText: 'demo_admin_001' }).count()) > 0,
      { label: 'search shows demo_admin_001', timeout: 8000 },
    );
    const adminRow = panel.locator('.user-row').filter({ hasText: 'demo_admin_001' }).first();
    assert(
      (await adminRow.locator('button.action').innerText()).trim() === '添加',
      'non-friend relation shows 添加: ' + (await adminRow.locator('button.action').innerText()),
    );
    await adminRow.locator('button.action').click();
    await waitToast(page, '好友申请已发送，等待对方确认');
    await until(
      async () => (await adminRow.locator('button.action').innerText()).includes('已发送'),
      { label: 'button becomes 已发送', timeout: 6000 },
    );
    const reqs = (await t.api.get('/api/chat/friends/requests')).data;
    assert(
      reqs.outgoing.some((r) => r.user.username === 'demo_admin_001'),
      'outgoing friend request exists via API',
    );

    // 新的朋友里出现发出的申请并撤回
    await panel.locator('.tabs button').filter({ hasText: '新的朋友' }).click();
    await until(
      async () => {
        const row = panel.locator('.user-row').filter({ hasText: '测试数据管理员 001' }).first();
        return (await row.count()) > 0 && (await row.innerText()).includes('等待对方确认');
      },
      { label: 'outgoing request listed', timeout: 8000 },
    );
    await t.shot('chat-friend-requests', page);
    await panel
      .locator('.user-row')
      .filter({ hasText: '测试数据管理员 001' })
      .first()
      .locator('button.action')
      .click();
    await waitToast(page, '已撤回好友申请');
    await until(
      async () => (await panel.locator('.user-row').filter({ hasText: '等待对方确认' }).count()) === 0,
      { label: 'outgoing request removed after cancel', timeout: 6000 },
    );
    const reqs2 = (await t.api.get('/api/chat/friends/requests')).data;
    assert(
      !reqs2.outgoing.some((r) => r.user.username === 'demo_admin_001'),
      'outgoing friend request cancelled via API',
    );
    await panel.locator('.panel-head button[title="关闭"]').click();
    await overlay.waitFor({ state: 'hidden', timeout: 5000 }).catch(() => {});
  });

  suite.test('聊天：发起群聊与修改群昵称弹窗操作区可用', async (t) => {
    ensureFixtures();
    const groupName = uniqueName('E2E弹窗群');
    const nickname = `群昵称-${Date.now() % 100000}`;
    let groupId = null;
    try {
      const page = await t.page();
      const { app } = await openChat(page);

      // 1) 发起群聊弹窗：底部操作区存在，名称为空时禁用，填写后可创建
      await app.locator('button.head-btn[title="发起群聊"]').click();
      const createDlg = dialogByTitle(page, '发起群聊');
      await createDlg.waitFor({ state: 'visible', timeout: 6000 });
      assert(
        (await createDlg.locator('.form-actions').count()) === 1,
        '发起群聊弹窗底部应有 .form-actions',
      );
      const createBtn = createDlg.getByRole('button', { name: '创建群聊', exact: true });
      await createBtn.waitFor({ state: 'visible', timeout: 4000 });
      assert(await createBtn.isDisabled(), '群聊名称为空时「创建群聊」应禁用');
      await createDlg.locator('input[placeholder="给群聊起个名字"]').fill(groupName);
      await until(async () => !(await createBtn.isDisabled()), { label: '创建群聊按钮可用' });
      await t.shot('chat-group-create-dialog', page);
      await createBtn.click();
      await waitToast(page, '群聊已创建', 8000);
      await createDlg.waitFor({ state: 'hidden', timeout: 6000 });
      const created = await until(
        async () => {
          const list = (await t.api.get('/api/chat/conversations?pageSize=200')).data.items || [];
          return list.find((c) => c.type === 'group' && c.displayName === groupName) || null;
        },
        { label: 'UI 创建的群聊已入库', timeout: 8000 },
      );
      groupId = created.id;
      await until(
        async () => (await app.locator('.chat-head .head-name').innerText()).includes(groupName),
        { label: '新群会话自动选中', timeout: 8000 },
      );

      // 2) 修改群昵称弹窗：底部操作区存在，可保存群昵称
      await app.locator('.chat-head button[title="群聊信息"]').click();
      const info = dialogByTitle(page, '群聊信息');
      await info.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await info.locator('.member-row').count()) >= 1, {
        label: 'group info lists members',
        timeout: 8000,
      });
      await info
        .locator('.member-row')
        .first()
        .getByRole('button', { name: '改群昵称', exact: true })
        .click();
      const nickDlg = dialogByTitle(page, '修改群昵称');
      await nickDlg.waitFor({ state: 'visible', timeout: 6000 });
      assert(
        (await nickDlg.locator('.form-actions').count()) === 1,
        '修改群昵称弹窗底部应有 .form-actions',
      );
      const nickSave = nickDlg.getByRole('button', { name: '保存', exact: true });
      await nickSave.waitFor({ state: 'visible', timeout: 4000 });
      await nickDlg.locator('input[placeholder="填写群昵称（最多 32 个字符）"]').fill(nickname);
      await t.shot('chat-group-nickname-dialog', page);
      await nickSave.click();
      await waitToast(page, '群昵称已保存', 8000);
      await nickDlg.waitFor({ state: 'hidden', timeout: 6000 });
      await until(
        async () => (await info.locator('.member-row').filter({ hasText: nickname }).count()) > 0,
        { label: '群昵称显示在成员列表', timeout: 8000 },
      );
    } finally {
      if (groupId) {
        await t.api.post(`/api/chat/groups/${groupId}/dissolve`, {}, { allowError: true }).catch(() => {});
      }
    }
  });

  suite.test('聊天：建群后资料编辑、邀请成员、消息/回复/转发/撤回、附件、置顶勿扰、多选、清空与解散', async (t) => {
    ensureFixtures();
    const name = uniqueName('E2E群');
    const editedName = name + '-改';
    const friend001Id = await peerIdByName(t.api, '测试数据好友 001');
    const friend002Id = await peerIdByName(t.api, '测试数据好友 002');
    let groupId = null;
    let dissolved = false;
    const created = await t.api.post('/api/chat/groups', {
      name,
      memberIds: [friend001Id, friend002Id],
    });
    groupId = created.data.id;

    const page = await t.page();
    const { win, app } = await openChat(page);

    try {
      // 点击新建群聊会话
      await selectContactBySearch(page, app, name, 'new group');
      assert(
        (await app.locator('.chat-head .head-status').innerText()).includes('3 人'),
        'group header shows 3 members: ' + (await app.locator('.chat-head .head-status').innerText()),
      );
      assert(
        (await app.locator('.contacts .contact.active').innerText()).includes(name),
        'new group is active contact',
      );

      // 群聊信息：成员、头像上传、改名与公告
      await app.locator('.chat-head button[title="群聊信息"]').click();
      let info = dialogByTitle(page, '群聊信息');
      await info.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await info.locator('.member-row').count()) === 3, {
        label: 'group info lists 3 members',
        timeout: 8000,
      });
      const memberTexts = await info.locator('.member-row').allInnerTexts();
      assert(memberTexts.some((x) => x.includes('admin')), 'members include admin');
      assert(memberTexts.some((x) => x.includes('测试数据好友 001')), 'members include friend 001');
      assert(memberTexts.some((x) => x.includes('测试数据好友 002')), 'members include friend 002');

      // 群头像上传
      const avatarPath = path.join(FIXTURES, `chat-group-avatar-${Date.now()}.png`);
      fs.writeFileSync(avatarPath, makePng(96, 96, [180, 90 + (Date.now() % 100), 70, 255]));
      await info.locator('.group-info-head input[type="file"]').setInputFiles(avatarPath);
      await waitToast(page, '群头像已更新', 12000);
      await until(
        async () => {
          const d = (await t.api.get(`/api/chat/groups/${groupId}`)).data;
          return Boolean(d.conversation.avatar);
        },
        { label: 'group avatar saved in API', timeout: 8000 },
      );
      await until(async () => (await info.locator('.group-info-avatar img').count()) > 0, {
        label: 'group avatar image rendered in dialog',
        timeout: 6000,
      });

      const annText = 'E2E群公告-' + Date.now();
      await info
        .locator('.group-info-section')
        .filter({ hasText: '群名称' })
        .locator('input')
        .fill(editedName);
      await info
        .locator('.group-info-section')
        .filter({ hasText: '群公告' })
        .locator('textarea')
        .fill(annText);
      await info.locator('.group-info-save').getByRole('button', { name: '保存资料', exact: true }).click();
      await waitToast(page, '群资料已更新', 8000);
      await until(
        async () => (await app.locator('.chat-head .head-name').innerText()).includes(editedName),
        { label: 'header reflects renamed group', timeout: 6000 },
      );
      const detail = (await t.api.get(`/api/chat/groups/${groupId}`)).data;
      assert(detail.conversation.name === editedName, 'group name saved');
      assert(detail.conversation.announcement === annText, 'group announcement saved');
      await t.shot('chat-group-info', page);

      // 邀请成员（好友 003）
      await info.locator('.group-members-head').getByRole('button', { name: '邀请成员', exact: true }).click();
      const inviteDlg = dialogByTitle(page, '邀请成员');
      await inviteDlg.waitFor({ state: 'visible', timeout: 6000 });
      const inviteSearch = inviteDlg.locator('.forward-search input.h-search__input');
      await inviteSearch.fill('demo_friend_003');
      await inviteSearch.press('Enter');
      await until(
        async () => (await inviteDlg.locator('.user-picker-row').filter({ hasText: 'demo_friend_003' }).count()) > 0,
        { label: 'invite search finds friend 003', timeout: 8000 },
      );
      await inviteDlg.locator('.user-picker-row').filter({ hasText: 'demo_friend_003' }).first().click();
      await until(async () => (await inviteDlg.locator('.picked-user').count()) === 1, {
        label: 'friend 003 picked for invite',
        timeout: 4000,
      });
      await inviteDlg.locator('.forward-actions').getByRole('button', { name: '邀请', exact: true }).click();
      await waitToast(page, '已邀请 1 位成员', 8000);
      await inviteDlg.waitFor({ state: 'hidden', timeout: 6000 });
      await until(
        async () => (await t.api.get(`/api/chat/groups/${groupId}`)).data.members.length === 4,
        { label: 'group member count 4 via API', timeout: 8000 },
      );
      await until(
        async () =>
          (await app.locator('.chat-head .head-status').innerText()).includes('4 人'),
        { label: 'header shows 4 members', timeout: 6000 },
      );
      await info.locator('.group-info-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await info.waitFor({ state: 'hidden', timeout: 5000 });

      // 发送文本消息
      const composer = app.locator('.composer textarea');
      assert(await app.locator('.send-btn').isDisabled(), 'send button disabled when empty');
      const msg1 = 'E2E群消息-' + Date.now();
      await composer.fill(msg1);
      assert(!(await app.locator('.send-btn').isDisabled()), 'send button enabled with draft');
      await app.locator('.send-btn').click();
      await until(
        async () => (await app.locator('.messages .msg-row.self').filter({ hasText: msg1 }).count()) > 0,
        { label: 'sent message appears', timeout: 8000 },
      );
      await until(async () => (await composer.inputValue()) === '', {
        label: 'composer cleared after send',
        timeout: 4000,
      });
      await until(
        async () => (await messages(t.api, groupId)).some((m) => m.content === msg1 && m.type === 'text'),
        { label: 'message persisted in API', timeout: 6000 },
      );

      // 回复上一条消息
      const row1 = app.locator('.messages .msg-row').filter({ hasText: msg1 }).first();
      await openMsgMenu(row1);
      await clickDropdown(page, '回复');
      await app.locator('.reply-bar').waitFor({ state: 'visible', timeout: 5000 });
      assert((await app.locator('.reply-bar').innerText()).includes(msg1), 'reply bar shows target text');
      const msg2 = 'E2E回复-' + Date.now();
      await composer.fill(msg2);
      await composer.press('Enter');
      await until(
        async () => {
          const rows = app.locator('.messages .msg-row').filter({ hasText: msg2 });
          if ((await rows.count()) === 0) return false;
          const quote = rows.first().locator('.reply-quote');
          return (await quote.count()) > 0 && (await quote.innerText()).includes(msg1);
        },
        { label: 'reply message has quote', timeout: 8000 },
      );
      await app.locator('.reply-bar').waitFor({ state: 'hidden', timeout: 4000 });

      // 转发到当前群聊
      await openMsgMenu(row1);
      await clickDropdown(page, '转发');
      const fwd = dialogByTitle(page, '转发消息');
      await fwd.waitFor({ state: 'visible', timeout: 6000 });
      const targetRow = fwd.locator('.forward-row').filter({ hasText: editedName }).first();
      await targetRow.waitFor({ state: 'visible', timeout: 8000 });
      await targetRow.click();
      await until(async () => ((await targetRow.getAttribute('class')) || '').includes('active'), {
        label: 'forward target selected',
        timeout: 3000,
      });
      await fwd.locator('.forward-actions').getByRole('button', { name: '转发', exact: true }).click();
      await waitToast(page, '已转发 1 条消息', 8000);
      await fwd.waitFor({ state: 'hidden', timeout: 5000 });
      await until(
        async () => (await messages(t.api, groupId)).filter((m) => m.content === msg1).length >= 2,
        { label: 'forwarded message added in API', timeout: 8000 },
      );

      // 撤回自己的回复消息
      const row2 = app.locator('.messages .msg-row').filter({ hasText: msg2 }).first();
      await openMsgMenu(row2);
      await clickDropdown(page, '撤回');
      const recallDlg = await confirmDialog(page, '撤回消息');
      await recallDlg.getByRole('button', { name: '撤回', exact: true }).click();
      await waitToast(page, '已撤回 1 条消息', 8000);
      await until(
        async () =>
          (await app.locator('.messages .system-row').filter({ hasText: '撤回了一条消息' }).count()) > 0,
        { label: 'recall system row appears', timeout: 8000 },
      );
      assert(
        (await app.locator('.messages .msg-row').filter({ hasText: msg2 }).count()) === 0,
        'recalled text message row removed',
      );
      const recalledApi = (await messages(t.api, groupId)).find((m) => m.content.includes('撤回了一条消息'));
      assert(recalledApi && recalledApi.type === 'system', 'recalled message becomes system in API');

      // 上传图片与文件
      const imgPath = path.join(FIXTURES, `chat-img-${Date.now()}.png`);
      fs.writeFileSync(imgPath, makePng(80, 60, [200, 70 + (Date.now() % 120), 120, 255]));
      const imgName = path.basename(imgPath);
      await app.locator('input[type="file"][accept="image/*"][multiple]').setInputFiles(imgPath);
      await until(async () => (await app.locator('.messages .image-wrap img').count()) > 0, {
        label: 'image attachment message appears',
        timeout: 15000,
      });
      await until(
        async () =>
          await app
            .locator('.messages .image-wrap img')
            .first()
            .evaluate((el) => el.complete && el.naturalWidth > 0)
            .catch(() => false),
        { label: 'image attachment loads', timeout: 8000 },
      );
      await until(
        async () => (await messages(t.api, groupId)).some((m) => m.type === 'image' && m.name === imgName),
        { label: 'image attachment persisted', timeout: 6000 },
      );

      const filePath = path.join(FIXTURES, `chat-file-${Date.now()}.txt`);
      const fileContent = 'haven chat e2e attachment ' + Date.now() + '\n';
      fs.writeFileSync(filePath, fileContent);
      const fileName = path.basename(filePath);
      await app.locator('input[type="file"][multiple]:not([accept])').setInputFiles(filePath);
      await until(
        async () =>
          (await app.locator('.messages .file-card').filter({ hasText: fileName }).count()) > 0,
        { label: 'file attachment card appears', timeout: 15000 },
      );
      const fileMsg = (await messages(t.api, groupId)).find((m) => m.type === 'file' && m.name === fileName);
      assert(fileMsg && fileMsg.size > 0, 'file attachment persisted with size');
      await t.shot('chat-attachments', page);

      // 勿扰模式
      await app.locator('.chat-head button[title="开启勿扰模式"]').click();
      await until(
        async () => (await app.locator('.chat-head button[title="关闭勿扰模式"]').count()) === 1,
        { label: 'mute button toggles to close', timeout: 6000 },
      );
      await until(
        async () => (await t.api.get(`/api/chat/conversations/${groupId}`)).data.muted === true,
        { label: 'conversation muted in API', timeout: 5000 },
      );
      await app.locator('.chat-head button[title="关闭勿扰模式"]').click();
      await until(
        async () => (await t.api.get(`/api/chat/conversations/${groupId}`)).data.muted === false,
        { label: 'conversation unmuted in API', timeout: 5000 },
      );

      // 置顶 / 取消置顶
      await app.locator('.chat-head button[title="更多操作"]').click();
      await clickDropdown(page, '置顶会话');
      await until(
        async () => (await t.api.get(`/api/chat/conversations/${groupId}`)).data.pinned === true,
        { label: 'conversation pinned in API', timeout: 6000 },
      );
      await until(
        async () =>
          (await app
            .locator('.contacts .contact')
            .filter({ hasText: editedName })
            .first()
            .locator('.pin-mark')
            .count()) > 0,
        { label: 'pin mark shown on contact', timeout: 6000 },
      );
      await app.locator('.chat-head button[title="更多操作"]').click();
      await clickDropdown(page, '取消置顶');
      await until(
        async () => (await t.api.get(`/api/chat/conversations/${groupId}`)).data.pinned === false,
        { label: 'conversation unpinned in API', timeout: 6000 },
      );

      // 多选消息
      await app.locator('.chat-head button[title="更多操作"]').click();
      await clickDropdown(page, '多选消息');
      const selBar = win.locator('.selection-bar');
      await selBar.waitFor({ state: 'visible', timeout: 5000 });
      assert((await selBar.innerText()).includes('已选 0 条'), 'selection bar starts at 0');
      await app.locator('.messages .msg-row .bubble').first().click({ position: { x: 6, y: 6 } });
      await until(async () => (await selBar.innerText()).includes('已选 1 条'), {
        label: 'message selected in multi-select',
        timeout: 5000,
      });
      await selBar.locator('.selection-clear').click();
      await selBar.waitFor({ state: 'hidden', timeout: 5000 });

      // 清空聊天
      await app.locator('.chat-head button[title="更多操作"]').click();
      await clickDropdown(page, '清空聊天');
      const clearDlg = await confirmDialog(page, '清空聊天');
      await clearDlg.getByRole('button', { name: '清空', exact: true }).click();
      await waitToast(page, '聊天记录已清空', 8000);
      await until(
        async () => (await app.locator('.messages').innerText().catch(() => '')).includes('还没有消息'),
        { label: 'chat view empty after clear', timeout: 8000 },
      );
      assert((await messages(t.api, groupId)).length === 0, 'messages cleared in API');

      // 解散群聊（群主）
      await app.locator('.chat-head button[title="群聊信息"]').click();
      info = dialogByTitle(page, '群聊信息');
      await info.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await info.locator('.member-row').count()) === 4, {
        label: 'group info reloaded with 4 members',
        timeout: 8000,
      });
      await info.locator('.group-info-footer').getByRole('button', { name: '解散群聊', exact: true }).click();
      const disDlg = await confirmDialog(page, '解散群聊');
      await disDlg.getByRole('button', { name: '解散', exact: true }).click();
      await waitToast(page, '群聊已解散', 8000);
      dissolved = true;
      await until(async () => !(await convs(t.api)).some((x) => x.id === groupId), {
        label: 'group dissolved in API',
        timeout: 8000,
      });
      await until(
        async () => (await app.locator('.contacts .contact').filter({ hasText: editedName }).count()) === 0,
        { label: 'dissolved group removed from contacts', timeout: 8000 },
      );
    } finally {
      if (!dissolved && groupId) {
        await t.api.post(`/api/chat/groups/${groupId}/dissolve`, {}, { allowError: true }).catch(() => {});
      }
    }
  });

  suite.test('聊天：双用户实时同步（新群、消息、改名、解散）与好友申请实时接受', async (t) => {
    ensureFixtures();
    const admin2Api = await new Api().login(ADMIN2.username, ADMIN2.password);
    const cleanupFriend = async () => {
      const reqs = await t.api.get('/api/chat/friends/requests', { allowError: true }).catch(() => null);
      if (reqs?.data?.outgoing) {
        for (const r of reqs.data.outgoing.filter((x) => x.user.username === ADMIN2.username)) {
          await t.api.del(`/api/chat/friends/requests/${r.id}`, undefined, { allowError: true }).catch(() => {});
        }
      }
      const reqs2 = await admin2Api.get('/api/chat/friends/requests', { allowError: true }).catch(() => null);
      if (reqs2?.data?.outgoing) {
        for (const r of reqs2.data.outgoing.filter((x) => x.user.username === 'admin')) {
          await admin2Api.del(`/api/chat/friends/requests/${r.id}`, undefined, { allowError: true }).catch(() => {});
        }
      }
      await t.api.del(`/api/chat/friends/${ADMIN2_ID}`, undefined, { allowError: true }).catch(() => {});
    };

    await cleanupFriend();

    const groupName = uniqueName('E2E实时群');
    const renamed = groupName + '-改';
    const friend001Id = await peerIdByName(t.api, '测试数据好友 001');
    let groupId = null;
    let dissolved = false;

    const adminPage = await t.page({ label: 'admin' });
    const friendPage = await t.page({ creds: DEMO_USER, label: 'friend' });
    const admin2Page = await t.page({ creds: ADMIN2, label: 'admin2' });
    const { app: adminApp } = await openChat(adminPage);
    const { app: friendApp } = await openChat(friendPage);
    const { app: admin2App } = await openChat(admin2Page);
    await closeNotifPanel(adminPage);
    await closeNotifPanel(friendPage);
    await closeNotifPanel(admin2Page);

    try {
      // 管理员通过 API 建群（界面建群存在缺陷），双方会话列表实时出现新群
      const g = await t.api.post('/api/chat/groups', { name: groupName, memberIds: [friend001Id] });
      groupId = g.data.id;
      await until(
        async () => (await friendApp.locator('.contacts .contact').filter({ hasText: groupName }).count()) > 0,
        { label: 'friend contact list gets new group in realtime', timeout: 10000 },
      );

      // 管理员从会话搜索里点开新群并发消息：好友端预览、未读数实时更新
      await selectContactBySearch(adminPage, adminApp, groupName, 'realtime group');
      const msg1 = 'E2E实时消息-' + Date.now();
      await sendChat(adminPage, adminApp, msg1);
      await until(
        async () =>
          (await friendApp.locator('.contacts .contact').filter({ hasText: groupName }).first().innerText()).includes(msg1),
        { label: 'friend sees message preview in realtime', timeout: 10000 },
      );
      const friendGroupContact = friendApp.locator('.contacts .contact').filter({ hasText: groupName }).first();
      assert((await friendGroupContact.locator('.unread').count()) > 0, 'friend unread badge appears');
      await friendGroupContact.click();
      await until(
        async () => (await friendApp.locator('.chat-head .head-name').innerText()).includes(groupName),
        { label: 'friend opens realtime group', timeout: 6000 },
      );
      await until(
        async () => (await friendApp.locator('.messages').innerText()).includes(msg1),
        { label: 'friend sees message content', timeout: 8000 },
      );
      await until(
        async () => (await friendApp.locator('.contacts .contact.active .unread').count()) === 0,
        { label: 'friend unread cleared when reading', timeout: 6000 },
      );

      // 好友回复：管理员端实时出现
      const msg2 = 'E2E实时回复-' + Date.now();
      await sendChat(friendPage, friendApp, msg2);
      await until(
        async () => (await adminApp.locator('.messages .msg-row').filter({ hasText: msg2 }).count()) > 0,
        { label: 'admin receives friend reply in realtime', timeout: 10000 },
      );
      const replyRow = adminApp.locator('.messages .msg-row').filter({ hasText: msg2 }).first();
      assert(!((await replyRow.getAttribute('class')) || '').includes('self'), 'received reply is not mine');
      assert((await replyRow.innerText()).includes('测试数据好友 001'), 'received reply shows sender name');
      await t.shot('chat-realtime-messages', adminPage);

      // 群改名与公告：好友端标题实时更新
      await adminApp.locator('.chat-head button[title="群聊信息"]').click();
      const info = dialogByTitle(adminPage, '群聊信息');
      await info.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await info.locator('.member-row').count()) === 2, {
        label: 'realtime group info 2 members',
        timeout: 6000,
      });
      await info.locator('.group-info-section').filter({ hasText: '群名称' }).locator('input').fill(renamed);
      await info
        .locator('.group-info-section')
        .filter({ hasText: '群公告' })
        .locator('textarea')
        .fill('实时同步公告-' + Date.now());
      await info.locator('.group-info-save').getByRole('button', { name: '保存资料', exact: true }).click();
      await waitToast(adminPage, '群资料已更新', 8000);
      await info.locator('.group-info-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await info.waitFor({ state: 'hidden', timeout: 5000 });
      await until(
        async () => (await friendApp.locator('.chat-head .head-name').innerText()).includes(renamed),
        { label: 'friend header updates renamed group realtime', timeout: 10000 },
      );
      await until(
        async () => (await friendApp.locator('.contacts .contact.active').innerText()).includes(renamed),
        { label: 'friend contact name updates realtime', timeout: 8000 },
      );

      // 管理员解散群聊：好友端实时移除会话并回到空态
      await adminApp.locator('.chat-head button[title="群聊信息"]').click();
      const info2 = dialogByTitle(adminPage, '群聊信息');
      await info2.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await info2.locator('.member-row').count()) === 2, {
        label: 'group info before dissolve',
        timeout: 6000,
      });
      await info2.locator('.group-info-footer').getByRole('button', { name: '解散群聊', exact: true }).click();
      const disDlg = await confirmDialog(adminPage, '解散群聊');
      await disDlg.getByRole('button', { name: '解散', exact: true }).click();
      await waitToast(adminPage, '群聊已解散', 8000);
      dissolved = true;
      await until(
        async () => (await friendApp.locator('.contacts .contact').filter({ hasText: renamed }).count()) === 0,
        { label: 'friend group removed realtime after dissolve', timeout: 10000 },
      );
      await until(
        async () => (await adminApp.locator('.contacts .contact').filter({ hasText: renamed }).count()) === 0,
        { label: 'admin group removed after dissolve', timeout: 8000 },
      );
      await until(async () => (await friendApp.locator('.empty').count()) > 0, {
        label: 'friend main area returns to empty state',
        timeout: 6000,
      });

      // 好友申请实时收发与接受
      await adminApp.locator('button.head-btn[title="添加朋友"]').click();
      const adminPanel = adminPage.locator('.friend-overlay .friend-panel');
      await adminPanel.waitFor({ state: 'visible', timeout: 6000 });
      await until(async () => (await adminPanel.locator('.user-row').count()) > 0, {
        label: 'admin friends panel loaded',
        timeout: 8000,
      });
      const adminAddInput = adminPanel.locator('.add-search input');
      await adminAddInput.fill('demo_admin_001');
      await adminAddInput.press('Enter');
      await until(
        async () => (await adminPanel.locator('.user-row').filter({ hasText: 'demo_admin_001' }).count()) > 0,
        { label: 'admin finds demo_admin_001', timeout: 8000 },
      );
      const row = adminPanel.locator('.user-row').filter({ hasText: 'demo_admin_001' }).first();
      await until(
        async () => (await row.locator('button.action').innerText()).trim() === '添加',
        { label: 'demo_admin_001 relation starts as none', timeout: 6000 },
      );
      await row.locator('button.action').click();
      await waitToast(adminPage, '好友申请已发送，等待对方确认');
      await until(
        async () => (await row.locator('button.action').innerText()).includes('已发送'),
        { label: 'admin request sent', timeout: 6000 },
      );

      // 对方端实时收到申请角标
      await until(
        async () =>
          (await admin2App.locator('button.head-btn[title="添加朋友"] .request-badge').count()) > 0,
        { label: 'admin2 friend request badge appears realtime', timeout: 8000 },
      );
      assert(
        (await admin2App.locator('button.head-btn[title="添加朋友"] .request-badge').innerText()).trim() === '1',
        'admin2 badge count 1: ' +
          (await admin2App.locator('button.head-btn[title="添加朋友"] .request-badge').innerText()),
      );

      // 对方打开好友面板 → 新的朋友 → 同意
      await admin2App.locator('button.head-btn[title="添加朋友"]').click();
      const admin2Panel = admin2Page.locator('.friend-overlay .friend-panel');
      await admin2Panel.waitFor({ state: 'visible', timeout: 6000 });
      await admin2Panel.locator('.tabs button').filter({ hasText: '新的朋友' }).click();
      await until(
        async () => {
          const r = admin2Panel.locator('.user-row').filter({ hasText: '管理员' }).first();
          return (await r.count()) > 0 && (await r.innerText()).includes('请求添加你为朋友');
        },
        { label: 'incoming request from admin appears', timeout: 8000 },
      );
      await t.shot('chat-friend-incoming', admin2Page);
      await admin2Panel
        .locator('.user-row')
        .filter({ hasText: '管理员' })
        .first()
        .locator('button.action.accept')
        .click();
      await waitToast(admin2Page, '你和 管理员 已经是朋友了', 8000);
      await until(
        async () => (await admin2Panel.locator('.user-row').filter({ hasText: '管理员' }).count()) === 0,
        { label: 'incoming request removed after accept', timeout: 6000 },
      );
      await until(
        async () => (await admin2App.locator('.contacts .contact').filter({ hasText: '管理员' }).count()) > 0,
        { label: 'admin2 gets new direct contact after accept', timeout: 8000 },
      );

      // 管理员端实时更新：搜索结果关系变为已是朋友
      await until(
        async () => (await row.locator('button.action').innerText()).includes('已是朋友'),
        { label: 'admin search row relation becomes friend', timeout: 8000 },
      );
      await until(
        async () =>
          (await admin2App.locator('button.head-btn[title="添加朋友"] .request-badge').count()) === 0,
        { label: 'admin2 request badge cleared after accept', timeout: 6000 },
      );

      // 关闭好友面板，进入新的私聊
      await adminPanel.locator('.panel-head button[title="关闭"]').click();
      await admin2Panel.locator('.panel-head button[title="关闭"]').click();
      await adminPage.locator('.friend-overlay').waitFor({ state: 'hidden', timeout: 4000 }).catch(() => {});
      await admin2Page.locator('.friend-overlay').waitFor({ state: 'hidden', timeout: 4000 }).catch(() => {});
      await admin2App.locator('.contacts .contact').filter({ hasText: '管理员' }).first().click();
      await until(
        async () => (await admin2App.locator('.chat-head .head-name').innerText()).includes('管理员'),
        { label: 'admin2 opens direct chat with admin', timeout: 6000 },
      );
      await selectContactBySearch(adminPage, adminApp, '测试数据管理员 001', 'new friend');
      const directMsg = 'E2E私聊-' + Date.now();
      await sendChat(admin2Page, admin2App, directMsg);
      await until(
        async () => (await adminApp.locator('.messages .msg-row').filter({ hasText: directMsg }).count()) > 0,
        { label: 'direct message delivered realtime', timeout: 10000 },
      );

      // 抖一抖（对方在线）
      await adminApp.locator('.composer-tools button[title="抖一抖"]').click();
      await waitToast(adminPage, '已抖一抖', 6000);
    } finally {
      if (!dissolved && groupId) {
        await t.api.post(`/api/chat/groups/${groupId}/dissolve`, {}, { allowError: true }).catch(() => {});
      }
      await cleanupFriend();
    }
  });
}
