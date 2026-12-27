import fs from 'node:fs';
import path from 'node:path';
import {
  gotoDesktop,
  openApp,
  sleep,
  until,
  assert,
  uniqueName,
  dialogByTitle,
  ensureFixtures,
  FIXTURES,
  makeWav,
  Api,
  DEMO_USER,
} from '../lib.mjs';

async function tracks(api, scope = 'mine', q = '') {
  const r = await api.get(
    `/api/music/tracks?scope=${scope}&page=1&pageSize=100${q ? `&q=${encodeURIComponent(q)}` : ''}`,
  );
  return r.data.items || [];
}
async function playlists(api) {
  const r = await api.get('/api/music/playlists?page=1&pageSize=100');
  return r.data.items || [];
}
async function trashTracks(api) {
  const r = await api.get('/api/music/tracks/trash?page=1&pageSize=100');
  return r.data.items || [];
}
async function trashPlaylists(api) {
  const r = await api.get('/api/music/playlists/trash?page=1&pageSize=100');
  return r.data.items || [];
}
async function playlistDetail(api, id) {
  const r = await api.get(`/api/music/playlists/${id}`);
  return r.data;
}
async function favoritePlaylists(api) {
  const r = await api.get('/api/music/playlists/favorites?page=1&pageSize=100');
  return r.data.items || [];
}
function nav(win, label) {
  return win.locator('.music-app .nav button').filter({ hasText: label }).first();
}
function trackRow(win, title) {
  return win.locator('.music-app .track').filter({ hasText: title }).first();
}
async function openRowMenu(page, row) {
  await row.hover();
  await row.locator('button[aria-label="更多操作"]').click();
  await page.locator('.n-dropdown-menu').last().waitFor({ state: 'visible', timeout: 4000 });
}
async function pickOption(page, text) {
  await page.locator('.n-dropdown-option').filter({ hasText: text }).last().click();
}
async function waitToastText(page, text) {
  await page.locator('.n-message').filter({ hasText: text }).last().waitFor({ state: 'visible', timeout: 5000 });
}
async function closeWin(win) {
  await win.locator('.titlebar button[title="关闭"]').last().click({ force: true }).catch(() => {});
  await sleep(350);
}
async function purgeTrack(api, id) {
  if (!id) return;
  if ((await tracks(api, 'mine')).some((x) => x.id === id)) {
    await api.del(`/api/music/tracks/${id}`).catch(() => {});
  }
  if ((await trashTracks(api)).some((x) => x.id === id)) {
    await api.post('/api/music/tracks/trash/purge', { ids: [id] }).catch(() => {});
  }
}
async function purgePlaylist(api, id) {
  if (!id) return;
  if ((await playlists(api)).some((x) => x.id === id)) {
    await api.del(`/api/music/playlists/${id}`).catch(() => {});
  }
  if ((await trashPlaylists(api)).some((x) => x.id === id)) {
    await api.post('/api/music/playlists/trash/purge', { ids: [id] }).catch(() => {});
  }
}

export default function register(suite) {
  suite.test('音乐：全部/我的/公开/收藏/历史视图、播放与历史、收藏与取消收藏', async (t) => {
    const page = await t.page();
    await gotoDesktop(page);
    const win = await openApp(page, '音乐');
    const app = win.locator('.music-app');
    await app.locator('.track').first().waitFor({ state: 'visible', timeout: 10000 });

    // 我的音乐默认视图
    assert((await nav(win, '我的音乐').getAttribute('class')).includes('active'), 'mine is default view');
    const titles = await app.locator('.track .track-title').allInnerTexts();
    assert(titles.some((x) => x.includes('测试数据曲目 001')), 'mine shows seed 001: ' + titles.join('|'));
    assert((await app.locator('.track').count()) === 4, 'mine has 4 seed tracks, got ' + (await app.locator('.track').count()));

    // 全部音乐
    await nav(win, '全部音乐').click();
    await until(async () => (await app.locator('.library-title-group').innerText()).includes('全部音乐'), { label: 'all view title', timeout: 5000 });
    await app.locator('.track').filter({ hasText: '测试数据曲目 001' }).first().waitFor({ state: 'visible', timeout: 6000 });
    assert((await app.locator('.track').count()) >= 4, 'all view lists tracks');

    // 播放一首歌
    await trackRow(win, '测试数据曲目 001').click();
    await until(async () => {
      const bar = app.locator('.player-bar');
      const cls = (await bar.getAttribute('class')) || '';
      const title = await bar.locator('.bar-title').innerText().catch(() => '');
      return !cls.includes('empty') && title.includes('测试数据曲目 001');
    }, { label: 'player bar shows playing track', timeout: 8000 });
    await app.locator('.player-bar .bar-cover').waitFor({ state: 'visible' });
    const toggleTitle = await app.locator('.player-bar .bar-btn').first().getAttribute('title');
    assert(['暂停', '播放', '缓冲中…', '在此设备播放'].includes(toggleTitle), 'toggle title: ' + toggleTitle);
    if (toggleTitle === '暂停' || toggleTitle === '播放') {
      await app.locator('.player-bar .bar-btn').first().click();
      await sleep(350);
    }

    // 播放历史出现该歌曲
    await nav(win, '播放历史').click();
    await until(async () => (await app.locator('.library-title-group').innerText()).includes('播放历史'), { label: 'history view title', timeout: 5000 });
    await until(async () => (await app.locator('.track').filter({ hasText: '测试数据曲目 001' }).count()) > 0, { label: 'history contains played track', timeout: 6000 });
    const histRow = trackRow(win, '测试数据曲目 001');
    assert((await histRow.locator('.track-history-time').count()) > 0, 'history row shows time');

    // 公开歌单空态
    await nav(win, '公开歌单').click();
    await until(async () => (await app.innerText()).includes('还没有公开歌单'), { label: 'public playlists empty', timeout: 6000 });

    // 收藏空态
    await nav(win, '我的收藏').click();
    await until(async () => (await app.innerText()).includes('还没有收藏的歌曲'), { label: 'favorites empty', timeout: 6000 });

    // 收藏与取消收藏
    await nav(win, '我的音乐').click();
    await trackRow(win, '测试数据曲目 002').waitFor({ state: 'visible', timeout: 6000 });
    const seed2 = (await tracks(t.api)).find((x) => x.title === '测试数据曲目 002');
    assert(seed2, 'seed 002 exists');
    await trackRow(win, '测试数据曲目 002').hover();
    await trackRow(win, '测试数据曲目 002').locator('.favorite-heart').click();
    await until(async () => (await t.api.get(`/api/music/tracks/${seed2.id}`)).data.favorite === true, { label: 'seed 002 favorited', timeout: 8000 });
    await nav(win, '我的收藏').click();
    await until(async () => (await app.locator('.track').filter({ hasText: '测试数据曲目 002' }).count()) > 0, { label: 'favorites view lists seed 002', timeout: 6000 });
    assert(!(await trackRow(win, '测试数据曲目 002').locator('.favorite-heart').count()), 'favorites view hides heart button');
    await openRowMenu(page, trackRow(win, '测试数据曲目 002'));
    await pickOption(page, '取消收藏');
    await until(async () => (await t.api.get(`/api/music/tracks/${seed2.id}`)).data.favorite === false, { label: 'seed 002 unfavorited', timeout: 8000 });
    await until(async () => (await app.locator('.track').filter({ hasText: '测试数据曲目 002' }).count()) === 0, { label: 'favorites view removes seed 002', timeout: 6000 });
    await t.shot('music-favorites-empty-after-unfavorite', page);
    await closeWin(win);
  });

  suite.test('音乐：上传、编辑信息、创建歌单、加入歌曲、公开歌单收藏/复制、回收站恢复与彻底删除', async (t) => {
    ensureFixtures();
    const page = await t.page();
    const uploadTitle = uniqueName('E2E音乐');
    const wavPath = path.join(FIXTURES, `${uploadTitle}.wav`);
    fs.writeFileSync(wavPath, makeWav(0.36, 300 + (Date.now() % 180)));
    const newTitle = uploadTitle + '-改';
    const playlistName = uniqueName('E2E歌单');
    const demoPlaylistName = uniqueName('E2E公开歌单');
    const demoTitle = uniqueName('E2E他人音乐');
    const demoWavPath = path.join(FIXTURES, `${demoTitle}.wav`);
    fs.writeFileSync(demoWavPath, makeWav(0.34, 420 + (Date.now() % 150)));

    let trackId = null;
    let playlistId = null;
    let copyPlaylistId = null;
    let demoApi = null;
    let demoPlaylistId = null;
    let demoTrackId = null;

    try {
      // 准备一位其他用户的公开歌单（用于公开歌单浏览/收藏/复制）
      demoApi = await new Api().login(DEMO_USER.username, DEMO_USER.password);
      const demoUp = await demoApi.upload('/api/music/upload', demoWavPath, { visibility: 'public' });
      demoTrackId = demoUp.data.id || demoUp.data.track?.id;
      assert(demoTrackId, 'demo upload returned track: ' + JSON.stringify(demoUp.data).slice(0, 300));
      const demoPl = await demoApi.post('/api/music/playlists', { name: demoPlaylistName, visibility: 'public' });
      demoPlaylistId = demoPl.data.id;
      const demoAdd = await demoApi.post(`/api/music/playlists/${demoPlaylistId}/tracks`, { trackId: demoTrackId });
      assert(demoAdd.status === 200, 'demo playlist add status ' + demoAdd.status);

      await gotoDesktop(page);
      const win = await openApp(page, '音乐');
      const app = win.locator('.music-app');
      await app.locator('.track').first().waitFor({ state: 'visible', timeout: 10000 });
      await nav(win, '我的音乐').click();
      await sleep(300);

      // 上传对话框
      await app.locator('button[aria-label="上传音乐"]').click();
      const upDlg = dialogByTitle(page, '上传音乐');
      await upDlg.waitFor({ state: 'visible', timeout: 5000 });
      await upDlg.locator('.upload-visibility-picker button').filter({ hasText: '公开' }).click();
      await app.locator('input[type="file"][accept="audio/*"]').setInputFiles(wavPath);
      await until(async () => (await upDlg.locator('.upload-file-summary').innerText().catch(() => '')).includes(`${uploadTitle}.wav`), { label: 'upload summary shows wav', timeout: 6000 });
      const startBtn = upDlg.getByRole('button', { name: '开始上传', exact: true });
      assert(!(await startBtn.isDisabled()), 'start upload button enabled');
      await t.shot('music-upload-dialog', page);
      await startBtn.click();
      await upDlg.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => {
        const found = (await tracks(t.api, 'mine')).find((x) => x.title === uploadTitle);
        if (found) trackId = found.id;
        return Boolean(found);
      }, { label: 'uploaded track in API', timeout: 12000 });
      const uploaded = await t.api.get(`/api/music/tracks/${trackId}`);
      assert(uploaded.data.visibility === 'public', 'uploaded visibility public');
      await until(async () => (await trackRow(win, uploadTitle).count()) > 0, { label: 'uploaded row visible', timeout: 8000 });

      // 编辑歌曲
      await openRowMenu(page, trackRow(win, uploadTitle));
      await pickOption(page, '编辑歌曲');
      const editDlg = dialogByTitle(page, '编辑歌曲');
      await editDlg.waitFor({ state: 'visible', timeout: 5000 });
      const titleInput = editDlg.locator('.n-form-item').filter({ hasText: '标题' }).locator('input').first();
      const artistInput = editDlg.locator('.n-form-item').filter({ hasText: '歌手' }).locator('input').first();
      const albumInput = editDlg.locator('.n-form-item').filter({ hasText: '专辑' }).locator('input').first();
      await until(async () => (await titleInput.inputValue().catch(() => '')) === uploadTitle, { label: 'edit form loaded', timeout: 6000 });
      await titleInput.fill(newTitle);
      await artistInput.fill('E2E歌手');
      await albumInput.fill('E2E专辑');
      await editDlg.locator('textarea').fill('[00:00.00]你好 E2E');
      await editDlg.getByRole('button', { name: '保存', exact: true }).click();
      await editDlg.waitFor({ state: 'hidden', timeout: 6000 });
      await until(async () => {
        const d = (await t.api.get(`/api/music/tracks/${trackId}`)).data;
        return d.title === newTitle && d.artist === 'E2E歌手' && d.album === 'E2E专辑' && (d.lyrics || '').includes('你好 E2E');
      }, { label: 'track edited', timeout: 8000 });
      await until(async () => (await trackRow(win, newTitle).count()) > 0, { label: 'edited track visible', timeout: 6000 });

      // 新建歌单（公开）
      await app.locator('button[aria-label="新建歌单"]').click();
      const plDlg = dialogByTitle(page, '新建歌单');
      await plDlg.waitFor({ state: 'visible', timeout: 5000 });
      await plDlg.locator('input').first().fill(playlistName);
      await plDlg.locator('.h-select-trigger').click();
      await page.locator('.h-select-option').filter({ hasText: /^公开$/ }).last().click();
      await plDlg.getByRole('button', { name: '创建', exact: true }).click();
      await plDlg.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => {
        const found = (await playlists(t.api)).find((x) => x.name === playlistName);
        if (found) playlistId = found.id;
        return Boolean(found);
      }, { label: 'playlist created', timeout: 8000 });
      assert((await playlists(t.api)).find((x) => x.id === playlistId).visibility === 'public', 'playlist visibility public');
      // 新建后自动进入歌单详情，空态
      await until(async () => (await app.innerText()).includes('歌单还没有歌曲'), { label: 'new playlist empty state', timeout: 6000 });

      // 把编辑后的歌曲加入歌单
      await nav(win, '我的音乐').click();
      await trackRow(win, newTitle).waitFor({ state: 'visible', timeout: 6000 });
      await trackRow(win, newTitle).hover();
      await trackRow(win, newTitle).locator('button[aria-label="添加"]').click();
      await pickOption(page, '加入歌单…');
      const addDlg = dialogByTitle(page, '加入歌单');
      await addDlg.waitFor({ state: 'visible', timeout: 5000 });
      await addDlg.locator('.playlist-option').filter({ hasText: playlistName }).click();
      await addDlg.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => {
        const detail = await playlistDetail(t.api, playlistId);
        return detail.tracks.some((x) => x.id === trackId);
      }, { label: 'track added to playlist', timeout: 8000 });
      await waitToastText(page, '已添加 1 首');

      // 公开歌单：自己的公开歌单不出现在「公开歌单」（该视图只列出其他用户的公开歌单）
      await nav(win, '公开歌单').click();
      const demoRow = app.locator('.public-playlist').filter({ hasText: demoPlaylistName }).first();
      await demoRow.waitFor({ state: 'visible', timeout: 10000 });
      assert((await demoRow.innerText()).includes('1 首'), 'demo public playlist shows 1 track: ' + (await demoRow.innerText()));
      assert((await app.locator('.public-playlist').filter({ hasText: playlistName }).count()) === 0, 'own public playlist excluded from public list');
      // 打开公开歌单详情
      await demoRow.locator('.public-playlist-info').click();
      await until(async () => (await app.locator('.library-title').innerText().catch(() => '')).includes(demoPlaylistName), { label: 'public playlist detail open', timeout: 6000 });
      await until(async () => (await app.locator('.track').filter({ hasText: demoTitle }).count()) > 0, { label: 'public detail shows track', timeout: 6000 });

      // 收藏公开歌单
      await app.locator('.library-title .visibility-btn').filter({ hasText: '收藏' }).first().click();
      await until(async () => (await favoritePlaylists(t.api)).some((x) => x.id === demoPlaylistId), { label: 'playlist favorited', timeout: 8000 });
      await waitToastText(page, '已收藏歌单');
      await t.shot('music-public-playlist-detail', page);

      // 收藏歌单 tab 可见
      await nav(win, '我的收藏').click();
      await app.locator('.favorites-tabs button').filter({ hasText: '收藏歌单' }).click();
      await until(async () => (await app.locator('.public-playlist').filter({ hasText: demoPlaylistName }).count()) > 0, { label: 'favorite playlist listed', timeout: 6000 });

      // 复制公开歌单到我的歌单
      await nav(win, '公开歌单').click();
      await app.locator('.public-playlist').filter({ hasText: demoPlaylistName }).first().waitFor({ state: 'visible', timeout: 8000 });
      const beforeIds = new Set((await playlists(t.api)).map((x) => x.id));
      // 进入公开歌单详情后使用「复制到我的歌单」
      await app.locator('.public-playlist').filter({ hasText: demoPlaylistName }).first().locator('.public-playlist-info').click();
      await until(async () => (await app.locator('.library-title').innerText().catch(() => '')).includes(demoPlaylistName), { label: 'public detail reopened', timeout: 6000 });
      await app.locator('.library-title .visibility-btn').filter({ hasText: '复制到我的歌单' }).click();
      await until(async () => {
        const list = await playlists(t.api);
        const found = list.find((x) => !beforeIds.has(x.id));
        if (found) copyPlaylistId = found.id;
        return Boolean(found);
      }, { label: 'public playlist copied', timeout: 8000 });
      await waitToastText(page, '已复制到');
      await until(async () => (await app.locator('.library-title').innerText().catch(() => '')).includes(demoPlaylistName), { label: 'copied playlist detail open', timeout: 6000 });
      await until(async () => (await app.locator('.track').filter({ hasText: demoTitle }).count()) > 0, { label: 'copied playlist has track', timeout: 6000 });
      const copiedName = (await playlists(t.api)).find((x) => x.id === copyPlaylistId).name;
      const sidebarCopy = app.locator('.sidebar .playlist').filter({ hasText: copiedName }).first();
      await sidebarCopy.waitFor({ state: 'visible', timeout: 6000 });
      // 侧栏自己的公开歌单也可点击打开
      const sidebarOwn = app.locator('.sidebar .playlist').filter({ hasText: playlistName }).first();
      await sidebarOwn.scrollIntoViewIfNeeded();
      await sidebarOwn.click();
      await until(async () => (await app.locator('.library-title').innerText().catch(() => '')).includes(playlistName), { label: 'own playlist detail open from sidebar', timeout: 6000 });
      await until(async () => (await app.locator('.track').filter({ hasText: newTitle }).count()) > 0, { label: 'own playlist shows uploaded track', timeout: 6000 });

      // 删除歌曲到回收站
      await nav(win, '我的音乐').click();
      await trackRow(win, newTitle).waitFor({ state: 'visible', timeout: 6000 });
      await openRowMenu(page, trackRow(win, newTitle));
      await pickOption(page, '删除歌曲');
      const delDlg = page.locator('.n-dialog').filter({ hasText: '删除音乐' }).last();
      await delDlg.waitFor({ state: 'visible', timeout: 5000 });
      await delDlg.getByRole('button', { name: '删除', exact: true }).click();
      await until(async () => (await trashTracks(t.api)).some((x) => x.id === trackId), { label: 'track moved to trash', timeout: 8000 });

      // 回收站恢复
      await app.locator('.side-foot .foot-btn').click();
      let td = dialogByTitle(page, '音乐回收站 · 歌曲');
      await td.waitFor({ state: 'visible', timeout: 5000 });
      let row = td.locator('.trash-row').filter({ hasText: newTitle }).first();
      await row.waitFor({ state: 'visible', timeout: 6000 });
      await row.click();
      await td.locator('.selection-bar .n-button').filter({ hasText: '恢复' }).click();
      await until(async () => (await tracks(t.api, 'mine')).some((x) => x.id === trackId), { label: 'track restored', timeout: 8000 });
      await until(async () => (await td.locator('.trash-row').filter({ hasText: newTitle }).count()) === 0, { label: 'restored row removed', timeout: 6000 });
      await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await td.waitFor({ state: 'hidden', timeout: 5000 });
      await until(async () => (await trackRow(win, newTitle).count()) > 0, { label: 'restored track visible', timeout: 8000 });

      // 再次删除并彻底删除
      await openRowMenu(page, trackRow(win, newTitle));
      await pickOption(page, '删除歌曲');
      await delDlg.waitFor({ state: 'visible', timeout: 5000 });
      await delDlg.getByRole('button', { name: '删除', exact: true }).click();
      await until(async () => (await trashTracks(t.api)).some((x) => x.id === trackId), { label: 'track trashed again', timeout: 8000 });
      await app.locator('.side-foot .foot-btn').click();
      td = dialogByTitle(page, '音乐回收站 · 歌曲');
      await td.waitFor({ state: 'visible', timeout: 5000 });
      row = td.locator('.trash-row').filter({ hasText: newTitle }).first();
      await row.waitFor({ state: 'visible', timeout: 6000 });
      await row.click();
      await td.locator('.selection-bar .n-button').filter({ hasText: '彻底删除' }).click();
      const purgeDlg = page.locator('.n-dialog').filter({ hasText: '彻底删除' }).last();
      await purgeDlg.waitFor({ state: 'visible', timeout: 5000 });
      await purgeDlg.getByRole('button', { name: '彻底删除', exact: true }).click();
      await until(async () => !(await trashTracks(t.api)).some((x) => x.id === trackId), { label: 'track purged', timeout: 8000 });
      assert(!(await tracks(t.api, 'mine')).some((x) => x.id === trackId), 'purged track absent');

      // 歌单回收站 Tab 空提示/关闭
      await td.locator('.trash-tabs button').filter({ hasText: '歌单' }).click();
      td = dialogByTitle(page, '音乐回收站 · 歌单');
      await td.waitFor({ state: 'visible', timeout: 5000 });
      assert((await td.innerText()).includes('回收站是空的'), 'playlist trash empty initially');
      await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await td.waitFor({ state: 'hidden', timeout: 5000 });

      // 删除自己的公开歌单到回收站
      const ownRow = app.locator('.sidebar .playlist').filter({ hasText: playlistName }).first();
      await ownRow.scrollIntoViewIfNeeded();
      await ownRow.hover();
      await ownRow.locator('.playlist-more').click();
      await pickOption(page, '删除歌单');
      const plDelDlg = page.locator('.n-dialog').filter({ hasText: '删除歌单' }).last();
      await plDelDlg.waitFor({ state: 'visible', timeout: 5000 });
      await plDelDlg.getByRole('button', { name: '删除', exact: true }).click();
      await until(async () => (await trashPlaylists(t.api)).some((x) => x.id === playlistId), { label: 'playlist trashed', timeout: 8000 });
      // 回收站歌单 Tab 彻底删除
      await app.locator('.side-foot .foot-btn').click();
      td = dialogByTitle(page, '音乐回收站 · 歌曲');
      await td.waitFor({ state: 'visible', timeout: 5000 });
      await td.locator('.trash-tabs button').filter({ hasText: '歌单' }).click();
      td = dialogByTitle(page, '音乐回收站 · 歌单');
      await td.waitFor({ state: 'visible', timeout: 5000 });
      row = td.locator('.trash-row').filter({ hasText: playlistName }).first();
      await row.waitFor({ state: 'visible', timeout: 6000 });
      await row.click();
      await td.locator('.selection-bar .n-button').filter({ hasText: '彻底删除' }).click();
      await purgeDlg.waitFor({ state: 'visible', timeout: 5000 });
      await purgeDlg.getByRole('button', { name: '彻底删除', exact: true }).click();
      await until(async () => !(await trashPlaylists(t.api)).some((x) => x.id === playlistId), { label: 'playlist purged', timeout: 8000 });
      assert(!(await playlists(t.api)).some((x) => x.id === playlistId), 'purged playlist absent');
      await t.shot('music-trash-after-purge', page);
      await td.locator('.trash-footer').getByRole('button', { name: '关闭', exact: true }).click();
      await td.waitFor({ state: 'hidden', timeout: 5000 });
      await closeWin(win);
    } finally {
      // 清理自建测试数据，避免失败遗留
      try {
        await purgeTrack(t.api, trackId);
        await purgePlaylist(t.api, playlistId);
        await purgePlaylist(t.api, copyPlaylistId);
        if (demoApi) {
          await purgePlaylist(demoApi, demoPlaylistId);
          await purgeTrack(demoApi, demoTrackId);
        }
      } catch (e) {
        console.log('music cleanup warning:', e.message);
      }
    }
  });
}
