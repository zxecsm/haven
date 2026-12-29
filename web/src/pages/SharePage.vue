<script setup lang="ts">
import IconArrowLeft from '~icons/lucide/arrow-left';
import IconBookmark from '~icons/lucide/bookmark';
import IconBookmarkPlus from '~icons/lucide/bookmark-plus';
import IconDownload from '~icons/lucide/download';
import IconEye from '~icons/lucide/eye';
import IconEyeOff from '~icons/lucide/eye-off';
import IconFile from '~icons/lucide/file';
import IconFolder from '~icons/lucide/folder';
import IconHeart from '~icons/lucide/heart';
import IconListPlus from '~icons/lucide/list-plus';
import IconLock from '~icons/lucide/lock';
import IconNotebookPen from '~icons/lucide/notebook-pen';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconSave from '~icons/lucide/save';
import { useElementSize, useStorage } from '@vueuse/core';
import { NVirtualList, useMessage } from 'naive-ui';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';

import type { CaptchaAnswer } from '@/api/auth';
import { bookmarksApi, hostOf } from '@/api/bookmarks';
import { ApiError } from '@/api/http';
import { musicApi } from '@/api/music';
import { notesApi } from '@/api/notes';
import { publicShareApi } from '@/api/shares';
import TreeAutoLoad from '@/apps/notes/TreeAutoLoad.vue';
import {
  buildNoteTree,
  findTreeNode,
  flattenVisibleNoteTree,
  type FlatNoteRow,
  type TreeNode,
} from '@/apps/notes/tree';
import SharePlaylistPlayer from '@/apps/shares/SharePlaylistPlayer.vue';
import PublicNoteTreeItem from '@/apps/shares/PublicNoteTreeItem.vue';
import logoPaw from '@/assets/images/logo-paw.png';
import BackToTop from '@/components/BackToTop.vue';
import CaptchaDialog from '@/components/CaptchaDialog.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import FolderSelect from '@/components/FolderSelect.vue';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import HavenLogo from '@/components/HavenLogo.vue';
import ImageViewer from '@/components/ImageViewer.vue';
import VirtualList from '@/components/VirtualList.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import { useNoteImagePreview } from '@/composables/useNoteImagePreview';
import { useAuthStore } from '@/stores/auth';
import { useSettingsStore } from '@/stores/settings';
import type {
  BookmarkGroup,
  MusicPlaylist,
  Notebook,
  NoteTreeResponse,
  PublicBookmark,
  PublicBookmarkShare,
  PublicFileShare,
  PublicNoteShare,
  PublicPlaylistShare,
  PublicShareInfo,
  PublicNotebookShare,
} from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { renderNoteMarkdown } from '@/utils/markdown';
import { BASE_FONT_SIZE } from '@/utils/rem';

const route = useRoute();
const router = useRouter();
const message = useMessage();
const auth = useAuthStore();
const settings = useSettingsStore();
const token = computed(() => String(route.params.token ?? ''));
/** .entry 固定 2.5rem 高，item-size 不能大于它，否则滚动时底部会少渲染出空白 */
const fileRowSize = computed(() => Math.round(2.5 * BASE_FONT_SIZE * settings.scale));

/* --------------------------- 书签分组卡片网格 --------------------------- */
/** 与书签窗口保持一致：卡片按行虚拟化，列数随容器宽度变化，行高由 ResizeObserver 测量 */
const BOOKMARK_GRID_GAP_REM = 0.875;
const BOOKMARK_CARD_MIN_HEIGHT_REM = 4;
const BOOKMARK_GRID_MIN_WIDTH_REM = 16;
const BOOKMARK_GRID_MIN_WIDTH_COMPACT_REM = 13;
const BOOKMARK_SCROLLBAR_TRACK_REM = 0.5;

const pageRoot = ref<HTMLElement | null>(null);
const bookmarkSectionRef = ref<HTMLElement | null>(null);
const { width: bookmarkWidth } = useElementSize(bookmarkSectionRef);
/** 与各应用一致：按分享页整体宽度判断是否进入紧凑卡片布局 */
const { width: sharePageWidth } = useElementSize(pageRoot);
const bookmarkCompact = computed(
  () => sharePageWidth.value > 0 && sharePageWidth.value < APP_COMPACT_WIDTH,
);
const bookmarkGridGap = computed(() =>
  Math.round(BOOKMARK_GRID_GAP_REM * BASE_FONT_SIZE * settings.scale),
);
const bookmarkRowSize = computed(
  () =>
    Math.round(BOOKMARK_CARD_MIN_HEIGHT_REM * BASE_FONT_SIZE * settings.scale) +
    bookmarkGridGap.value,
);
const bookmarkGridMinWidth = computed(() =>
  Math.round(
    (bookmarkCompact.value ? BOOKMARK_GRID_MIN_WIDTH_COMPACT_REM : BOOKMARK_GRID_MIN_WIDTH_REM) *
      BASE_FONT_SIZE *
      settings.scale,
  ),
);
/** 列表贴卡片右边滚动，内容区宽度要扣掉虚拟列表预留的滚动条宽度 */
const bookmarkGridAvailableWidth = computed(() =>
  Math.max(
    0,
    bookmarkWidth.value -
      Math.round(BOOKMARK_SCROLLBAR_TRACK_REM * BASE_FONT_SIZE * settings.scale),
  ),
);
const bookmarkGridColumns = computed(() => {
  const width = bookmarkGridAvailableWidth.value;
  if (width <= 0) return 1;
  return Math.max(
    1,
    Math.floor(
      (width + bookmarkGridGap.value) / (bookmarkGridMinWidth.value + bookmarkGridGap.value),
    ),
  );
});

const info = ref<PublicShareInfo | null>(null);
const loading = ref(true);
const error = ref('');
const needPassword = ref(false);
const password = ref('');
const unlocking = ref(false);
const captchaOpen = ref(false);
const captchaSubmitting = ref(false);
const captchaError = ref('');
const captchaReloadKey = ref(0);
const currentPath = ref('');
const filePageSize = ref(100);
const fileNextCursor = ref<string | null>(null);
const fileLoadingMore = ref(false);
const showHidden = useStorage('haven:share:hidden', false);
let fileLoadSeq = 0;

const owner = computed(() => info.value?.owner ?? null);
const ownerName = computed(() => owner.value?.displayName || owner.value?.username || '');
const ownerInitial = computed(() => (ownerName.value[0] ?? '?').toUpperCase());
const ownerShowHandle = computed(() =>
  Boolean(owner.value && owner.value.displayName !== owner.value.username),
);
const ownerAvatarFailed = ref(false);

const {
  open: imagePreviewOpen,
  images: imagePreviewImages,
  start: imagePreviewStart,
  onClick: onPreviewImageClick,
  onKeydown: onPreviewImageKeydown,
} = useNoteImagePreview();

watch(
  () => owner.value?.avatar,
  () => {
    ownerAvatarFailed.value = false;
  },
);

const pathSegments = computed(() => currentPath.value.split('/').filter(Boolean));
const fileShare = computed(() =>
  info.value && (info.value.share.kind === 'file' || info.value.share.kind === 'dir')
    ? (info.value as PublicFileShare)
    : null,
);
const noteShare = computed(() =>
  info.value?.share.kind === 'note' ? (info.value as PublicNoteShare) : null,
);
const bookmarkShare = computed(() =>
  info.value?.share.kind === 'bookmark_group' ? (info.value as PublicBookmarkShare) : null,
);
const playlistShare = computed(() =>
  info.value?.share.kind === 'playlist' ? (info.value as PublicPlaylistShare) : null,
);
const playlistMvCount = computed(
  () => playlistShare.value?.tracks.filter((track) => track.hasVideo).length ?? 0,
);
const notebookShare = computed(() =>
  info.value?.share.kind === 'notebook' ? (info.value as PublicNotebookShare) : null,
);

const notebookData = ref<NoteTreeResponse>({ folders: [], notes: [] });
const notebookTree = computed(() => buildNoteTree(notebookData.value));
const notebookExpanded = ref<Record<string, boolean>>({});
const notebookSidebarOpen = ref(false);
const notebookMore = ref<Record<string, string | null>>({});
const notebookLoading = ref<Record<string, boolean>>({});
const notebookLoaded = ref<Record<string, boolean>>({});
const notebookRowSize = computed(() => Math.round(1.875 * BASE_FONT_SIZE * settings.scale));
const shareListTopInset = computed(() => Math.round(0.25 * BASE_FONT_SIZE * settings.scale));
/** 与 PublicNoteTreeItem 的行高保持一致，把展开后的树拍平成固定高度行 */
const notebookRows = computed<FlatNoteRow[]>(() =>
  flattenVisibleNoteTree(
    notebookTree.value,
    notebookExpanded.value,
    notebookMore.value,
    notebookLoading.value,
    'root',
  ),
);
const notebookListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const notebookListContainer = useVirtualScrollContainer(notebookListRef);
const selectedNotebookId = ref<string | null>(null);
const selectedNotebookNote = ref<PublicNoteShare['note'] | null>(null);
const notebookNoteLoading = ref(false);
let notebookNoteSeq = 0;
const notebookNoteHtml = computed(() =>
  selectedNotebookNote.value ? renderNoteMarkdown(selectedNotebookNote.value.content) : '',
);

const bookmarkItems = ref<PublicBookmark[]>([]);
const bookmarkLoading = ref(false);
const bookmarkError = ref('');
const bookmarkPageSize = ref(50);
const bookmarkTotal = ref(0);
const bookmarkNextCursor = ref<string | null>(null);
let bookmarkSeq = 0;

const bookmarkRows = computed(() => {
  const columns = bookmarkGridColumns.value;
  const rows: Array<{ key: string; items: PublicBookmark[] }> = [];
  for (let index = 0; index < bookmarkItems.value.length; index += columns) {
    const rowItems = bookmarkItems.value.slice(index, index + columns);
    rows.push({ key: rowItems.map((item) => item.id).join('|'), items: rowItems });
  }
  return rows;
});

const savingKind = ref<'note' | 'playlist' | 'favorite' | 'bookmarks' | 'file' | ''>('');
const savingBookmarkId = ref('');
const savingTrackId = ref('');
const savingEntryPaths = ref<Set<string>>(new Set());
const fileSavingBusy = computed(
  () => savingKind.value === 'file' || savingEntryPaths.value.size > 0,
);
const playlistFavorited = ref(false);
function syncPlaylistFavorite(): void {
  playlistFavorited.value = playlistShare.value?.playlist.favorite ?? false;
}
/** 自己访问自己的分享时不展示任何保存 / 收藏入口；服务端标记优先，登录用户名兜底 */
const isOwnShare = computed(() => {
  if (info.value?.viewerIsOwner) return true;
  const viewer = auth.user?.username.trim().toLowerCase();
  const shareOwner = owner.value?.username.trim().toLowerCase();
  return Boolean(viewer && shareOwner && viewer === shareOwner);
});

function requireLogin(): boolean {
  if (auth.user) return true;
  void router.push({ name: 'login', query: { redirect: route.fullPath } });
  return false;
}

function saveLabel(label: string, kind: typeof savingKind.value): string {
  return savingKind.value === kind ? '保存中…' : label;
}

const NOTE_SAVE_ROOT = '__root__';
/** 保存笔记时的分类下拉：与笔记窗口移动分组一致，小账号全量，大账号远程搜索 */
const NOTE_FOLDER_REMOTE_THRESHOLD = 2000;
const noteSaveOpen = ref(false);
const noteSaveBusy = ref(false);
const noteTargetId = ref(NOTE_SAVE_ROOT);
const noteFolderNodes = ref<Notebook[]>([]);
const noteFolderLoading = ref(false);
const noteFolderRemote = ref(false);
let noteFolderSeq = 0;
let noteFolderSearchTimer: ReturnType<typeof setTimeout> | null = null;

function invalidateNoteSaveFolders(): void {
  noteFolderNodes.value = [];
  noteFolderRemote.value = false;
  noteFolderLoading.value = false;
  noteFolderSeq += 1;
  if (noteFolderSearchTimer) {
    clearTimeout(noteFolderSearchTimer);
    noteFolderSearchTimer = null;
  }
}

async function ensureNoteSaveFolders(): Promise<void> {
  const seq = ++noteFolderSeq;
  noteFolderLoading.value = true;
  try {
    const { total } = await notesApi.notebooksCount();
    if (seq !== noteFolderSeq) return;

    if (total > NOTE_FOLDER_REMOTE_THRESHOLD) {
      noteFolderRemote.value = true;
      noteFolderNodes.value = [];
    } else {
      noteFolderRemote.value = false;
      const items = await notesApi.notebooks();
      if (seq !== noteFolderSeq) return;
      noteFolderNodes.value = items;
    }
  } catch (error) {
    if (seq === noteFolderSeq) message.error((error as Error).message);
  } finally {
    if (seq === noteFolderSeq) noteFolderLoading.value = false;
  }
}

function onNoteSaveFolderSearch(query: string): void {
  if (!noteFolderRemote.value) return;

  if (noteFolderSearchTimer) clearTimeout(noteFolderSearchTimer);
  const keyword = query.trim();
  if (!keyword) {
    noteFolderNodes.value = [];
    return;
  }

  noteFolderSearchTimer = setTimeout(() => {
    noteFolderSearchTimer = null;
    const seq = ++noteFolderSeq;
    noteFolderLoading.value = true;
    void notesApi
      .searchNotebooks(keyword)
      .then((items) => {
        if (seq === noteFolderSeq) noteFolderNodes.value = items;
      })
      .catch((error) => {
        if (seq === noteFolderSeq) message.error((error as Error).message);
      })
      .finally(() => {
        if (seq === noteFolderSeq) noteFolderLoading.value = false;
      });
  }, 200);
}

function openNoteSave(): void {
  if (isOwnShare.value || !requireLogin()) return;
  noteTargetId.value = NOTE_SAVE_ROOT;
  noteSaveOpen.value = true;
  invalidateNoteSaveFolders();
  void ensureNoteSaveFolders();
}

async function confirmNoteSave(): Promise<void> {
  if (noteSaveBusy.value) return;
  const notebookId = noteTargetId.value === NOTE_SAVE_ROOT ? undefined : noteTargetId.value;
  noteSaveBusy.value = true;
  savingKind.value = 'note';
  try {
    await publicShareApi.save(token.value, { notebookId });
    message.success(notebookId ? '已保存到目标分类' : '已保存到我的笔记');
    noteSaveOpen.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    noteSaveBusy.value = false;
    savingKind.value = '';
  }
}

async function savePlaylist(): Promise<void> {
  await openMusicSave();
}

const musicSaveOpen = ref(false);
const musicSaveBusy = ref(false);
const musicSaveTrackId = ref('');
const musicTargetPlaylistId = ref('');
const userPlaylists = ref<MusicPlaylist[]>([]);

const musicPlaylistNodes = computed(() =>
  userPlaylists.value.map((playlist, index) => ({
    id: playlist.id,
    name: playlist.name,
    sortOrder: index,
  })),
);

/** 目标歌单选择器首项：新建歌单，或只保存到音乐库 */
const musicRootLabel = computed(() => (musicSaveTrackId.value ? '仅保存到音乐库' : '新建歌单'));

async function openMusicSave(trackId = ''): Promise<void> {
  if (isOwnShare.value || !requireLogin()) return;
  musicSaveTrackId.value = trackId;
  musicTargetPlaylistId.value = '';
  try {
    userPlaylists.value = await musicApi.playlists();
  } catch {
    userPlaylists.value = [];
  }
  musicSaveOpen.value = true;
}

async function confirmMusicSave(): Promise<void> {
  if (musicSaveBusy.value || isOwnShare.value || !requireLogin()) return;
  const trackId = musicSaveTrackId.value;
  const playlistId = musicTargetPlaylistId.value || undefined;
  musicSaveBusy.value = true;
  if (trackId) savingTrackId.value = trackId;
  else savingKind.value = 'playlist';
  try {
    if (trackId) {
      await publicShareApi.save(token.value, { trackId, playlistId });
      message.success(playlistId ? '单曲已保存并加入歌单' : '单曲已保存到我的音乐');
    } else {
      await publicShareApi.save(token.value, { playlistId });
      message.success(playlistId ? '已保存到目标歌单' : '已保存到我的歌单');
    }
    musicSaveOpen.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    musicSaveBusy.value = false;
    savingTrackId.value = '';
    savingKind.value = '';
  }
}

async function favoritePlaylist(): Promise<void> {
  if (isOwnShare.value || !requireLogin() || !playlistShare.value) return;
  const share = playlistShare.value;
  const next = !playlistFavorited.value;
  savingKind.value = 'favorite';
  try {
    const updated = await musicApi.favoritePlaylist(share.playlist.id, next);
    playlistFavorited.value = updated.favorite;
    share.playlist.favorite = updated.favorite;
    share.playlist.favoriteCount = updated.favoriteCount;
    message.success(updated.favorite ? '已收藏歌单' : '已取消收藏歌单');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingKind.value = '';
  }
}

const BOOKMARK_SAVE_ROOT = '__root__';
const bookmarkSaveOpen = ref(false);
const bookmarkSaveBusy = ref(false);
const bookmarkSaveBookmarkId = ref('');
const bookmarkTargetId = ref(BOOKMARK_SAVE_ROOT);
const bookmarkSaveGroups = ref<BookmarkGroup[]>([]);
const bookmarkSaveLoading = ref(false);
let bookmarkSaveSeq = 0;

async function openBookmarkSave(bookmarkId = ''): Promise<void> {
  if (isOwnShare.value || !requireLogin()) return;
  bookmarkSaveBookmarkId.value = bookmarkId;
  bookmarkTargetId.value = BOOKMARK_SAVE_ROOT;
  bookmarkSaveOpen.value = true;
  const seq = ++bookmarkSaveSeq;
  bookmarkSaveLoading.value = true;
  try {
    const tree = await bookmarksApi.tree();
    if (seq !== bookmarkSaveSeq) return;
    bookmarkSaveGroups.value = tree.groups;
  } catch (error) {
    if (seq !== bookmarkSaveSeq) return;
    bookmarkSaveGroups.value = [];
    message.error((error as Error).message);
  } finally {
    if (seq === bookmarkSaveSeq) bookmarkSaveLoading.value = false;
  }
}

async function confirmBookmarkSave(): Promise<void> {
  if (bookmarkSaveBusy.value) return;
  const bookmarkId = bookmarkSaveBookmarkId.value;
  const groupId =
    bookmarkTargetId.value === BOOKMARK_SAVE_ROOT ? undefined : bookmarkTargetId.value;
  bookmarkSaveBusy.value = true;
  if (bookmarkId) savingBookmarkId.value = bookmarkId;
  else savingKind.value = 'bookmarks';
  try {
    await publicShareApi.save(token.value, bookmarkId ? { bookmarkId, groupId } : { groupId });
    if (bookmarkId) {
      message.success(groupId ? '书签已保存到目标分组' : '书签已保存到我的书签');
    } else {
      message.success(groupId ? '分组已保存到目标分组' : '已保存到我的书签');
    }
    bookmarkSaveOpen.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    bookmarkSaveBusy.value = false;
    if (bookmarkId) savingBookmarkId.value = '';
    else savingKind.value = '';
  }
}

async function saveTrack(trackId: string): Promise<void> {
  await openMusicSave(trackId);
}

async function saveEntry(entryPath: string): Promise<void> {
  if (isOwnShare.value || !requireLogin() || fileSavingBusy.value) return;
  savingEntryPaths.value = new Set([...savingEntryPaths.value, entryPath]);
  try {
    const result = await publicShareApi.save(token.value, {
      destPath: '/',
      entryPath,
    });
    message.success(result.kind === 'task' ? '已开始保存到我的文件' : '已保存到我的文件');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    const next = new Set(savingEntryPaths.value);
    next.delete(entryPath);
    savingEntryPaths.value = next;
  }
}

function loadTrackLyrics(trackId: string): Promise<string> {
  return publicShareApi.trackLyrics(token.value, trackId).then((result) => result.lyrics);
}

async function saveSharedFile(): Promise<void> {
  if (isOwnShare.value || !requireLogin() || fileSavingBusy.value) return;
  savingKind.value = 'file';
  try {
    const result = await publicShareApi.save(token.value, { destPath: '/' });
    message.success(result.kind === 'task' ? '已开始保存到我的文件' : '已保存到我的文件');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingKind.value = '';
  }
}

const isFileShare = computed(() => info.value?.share.kind === 'file');
const noteHtml = computed(() =>
  info.value?.share.kind === 'note' ? renderNoteMarkdown(noteShare.value!.note.content) : '',
);

function applyMeta(): void {
  let robots = document.querySelector<HTMLMetaElement>('meta[name="robots"]');
  if (!robots) {
    robots = document.createElement('meta');
    robots.name = 'robots';
    document.head.append(robots);
  }
  robots.content = 'noindex,nofollow';
}

async function load(path = currentPath.value, silent = false): Promise<void> {
  const seq = ++fileLoadSeq;
  if (!silent) loading.value = true;
  error.value = '';
  try {
    const next = await publicShareApi.info(
      token.value,
      path || undefined,
      1,
      filePageSize.value,
      undefined,
      showHidden.value,
    );
    if (seq !== fileLoadSeq) return;
    info.value = next;
    syncPlaylistFavorite();
    currentPath.value = fileShare.value?.path ?? '';
    fileNextCursor.value = fileShare.value?.nextCursor ?? null;
    document.title = `${info.value.share.title} · Haven 分享`;
    needPassword.value = false;
    if (notebookShare.value) await loadNotebookRoot();
    else if (bookmarkShare.value) {
      bookmarkTotal.value = bookmarkShare.value.total;
      bookmarkNextCursor.value = null;
      await loadBookmarkPage(true);
    }
  } catch (err) {
    if (seq !== fileLoadSeq) return;
    if (err instanceof ApiError && err.code === 'SHARE_PASSWORD') {
      needPassword.value = true;
    } else if (silent) {
      message.error((err as Error).message);
    } else {
      error.value = (err as Error).message;
    }
  } finally {
    if (!silent && seq === fileLoadSeq) loading.value = false;
  }
}

function toggleShowHidden(): void {
  showHidden.value = !showHidden.value;
  scrollPageTop();
  fileNextCursor.value = null;
  fileLoadingMore.value = false;
  void load(currentPath.value, true);
}

async function loadMoreFiles(): Promise<void> {
  const cursor = fileNextCursor.value;
  const current = fileShare.value;
  if (!cursor || !current || fileLoadingMore.value) return;

  fileLoadingMore.value = true;
  try {
    const next = await publicShareApi.info(
      token.value,
      current.path || undefined,
      1,
      filePageSize.value,
      cursor,
      showHidden.value,
    );
    if (next.share.kind !== 'file' && next.share.kind !== 'dir') return;
    const nextFile = next as PublicFileShare;
    if (nextFile.path !== current.path) return;
    const known = new Set(current.entries.map((entry) => entry.relPath));
    current.entries = [
      ...current.entries,
      ...nextFile.entries.filter((entry) => !known.has(entry.relPath)),
    ];
    current.total = nextFile.total;
    current.page = nextFile.page;
    current.pageSize = nextFile.pageSize;
    current.nextCursor = nextFile.nextCursor;
    fileNextCursor.value = nextFile.nextCursor;
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    fileLoadingMore.value = false;
  }
}

async function unlock(captcha?: CaptchaAnswer): Promise<void> {
  if (!password.value) return;
  const captchaAttempt = captcha !== undefined;
  if (captchaAttempt) {
    captchaSubmitting.value = true;
    captchaError.value = '';
  } else {
    unlocking.value = true;
    error.value = '';
  }
  try {
    const next = await publicShareApi.unlock(token.value, password.value, captcha);
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    info.value = next;
    syncPlaylistFavorite();
    currentPath.value = fileShare.value?.path ?? '';
    fileNextCursor.value = fileShare.value?.nextCursor ?? null;
    fileLoadingMore.value = false;
    needPassword.value = false;
    password.value = '';
    document.title = `${info.value.share.title} · Haven 分享`;
    if (fileShare.value && info.value.share.kind === 'dir' && showHidden.value) {
      await load('');
      return;
    }
    if (notebookShare.value) await loadNotebookRoot();
    else if (bookmarkShare.value) {
      bookmarkTotal.value = bookmarkShare.value.total;
      bookmarkNextCursor.value = null;
      await loadBookmarkPage(true);
    }
  } catch (err) {
    const errorCode = err instanceof ApiError ? err.code : '';
    if (!captchaAttempt && errorCode === 'SHARE_CAPTCHA_REQUIRED') {
      captchaError.value = '';
      if (captchaOpen.value) captchaReloadKey.value += 1;
      captchaOpen.value = true;
      return;
    }
    if (captchaAttempt && errorCode === 'SHARE_CAPTCHA_INVALID') {
      captchaError.value = (err as Error).message;
      captchaReloadKey.value += 1;
      return;
    }
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    error.value = (err as Error).message;
  } finally {
    if (captchaAttempt) {
      captchaSubmitting.value = false;
    } else {
      unlocking.value = false;
    }
  }
}

function onCaptchaSubmit(answer: CaptchaAnswer): void {
  if (captchaSubmitting.value) return;
  void unlock(answer);
}

async function loadBookmarkPage(reset = false): Promise<void> {
  if (!bookmarkShare.value) return;
  const seq = ++bookmarkSeq;
  bookmarkLoading.value = true;
  bookmarkError.value = '';
  try {
    const result = await publicShareApi.bookmarkPage(
      token.value,
      1,
      bookmarkPageSize.value,
      reset ? undefined : (bookmarkNextCursor.value ?? undefined),
    );
    if (seq !== bookmarkSeq) return;
    if (reset) {
      bookmarkItems.value = result.items;
    } else {
      const known = new Set(bookmarkItems.value.map((item) => item.id));
      bookmarkItems.value = [
        ...bookmarkItems.value,
        ...result.items.filter((item) => !known.has(item.id)),
      ];
    }
    bookmarkTotal.value = result.total;
    bookmarkNextCursor.value = result.nextCursor;
  } catch (err) {
    if (seq !== bookmarkSeq) return;
    bookmarkError.value = (err as Error).message;
  } finally {
    if (seq === bookmarkSeq) bookmarkLoading.value = false;
  }
}

async function loadMoreBookmarks(): Promise<void> {
  if (bookmarkLoading.value || !bookmarkNextCursor.value) return;
  await loadBookmarkPage(false);
}

function scrollPageTop(): void {
  pageRoot.value?.scrollTo({ top: 0, behavior: 'smooth' });
}

function openFolder(relPath: string): void {
  scrollPageTop();
  fileNextCursor.value = null;
  void load(relPath);
}

function notebookKey(node: TreeNode): string {
  return `${node.kind}:${node.id}`;
}

function mergeNotebookPage(page: {
  folders: NoteTreeResponse['folders'];
  notes: NoteTreeResponse['notes'];
}): void {
  const folders = new Map(notebookData.value.folders.map((item) => [item.id, item]));
  for (const folder of page.folders) folders.set(folder.id, folder);

  const notes = new Map(notebookData.value.notes.map((item) => [item.id, item]));
  for (const note of page.notes) notes.set(note.id, note);

  notebookData.value = { folders: [...folders.values()], notes: [...notes.values()] };
}

async function loadNotebookRoot(): Promise<void> {
  const page = await publicShareApi.notebookChildren(token.value);
  notebookNoteSeq += 1;
  notebookData.value = { folders: page.folders, notes: page.notes };
  notebookLoaded.value = { root: true };
  notebookMore.value = { root: page.nextCursor };
  notebookLoading.value = {};
  notebookExpanded.value = {};
  notebookSidebarOpen.value = false;
  selectedNotebookId.value = null;
  selectedNotebookNote.value = null;
  notebookNoteLoading.value = false;
}

async function ensureNotebookChildren(node: TreeNode): Promise<void> {
  const key = notebookKey(node);
  if (notebookLoaded.value[key] || notebookLoading.value[key]) return;

  notebookLoading.value = { ...notebookLoading.value, [key]: true };
  try {
    const page = await publicShareApi.notebookChildren(token.value, node.id);
    mergeNotebookPage(page);
    notebookLoaded.value = { ...notebookLoaded.value, [key]: true };
    notebookMore.value = { ...notebookMore.value, [key]: page.nextCursor };
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    notebookLoading.value = { ...notebookLoading.value, [key]: false };
  }
}

async function toggleNotebookNode(id: string, open: boolean): Promise<void> {
  notebookExpanded.value = { ...notebookExpanded.value, [id]: open };
  if (!open) return;
  const node = findTreeNode(notebookTree.value, id);
  if (node) await ensureNotebookChildren(node);
}

async function loadMoreNotebook(id: string | null): Promise<void> {
  const node = id ? findTreeNode(notebookTree.value, id) : null;
  const key = node ? notebookKey(node) : 'root';
  const cursor = notebookMore.value[key];
  if (!cursor || notebookLoading.value[key]) return;

  notebookLoading.value = { ...notebookLoading.value, [key]: true };
  try {
    const page = await publicShareApi.notebookChildren(token.value, id ?? undefined, cursor);
    mergeNotebookPage(page);
    notebookMore.value = { ...notebookMore.value, [key]: page.nextCursor };
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    notebookLoading.value = { ...notebookLoading.value, [key]: false };
  }
}

function selectNotebookNode(id: string): void {
  selectedNotebookId.value = id;
  const node = findTreeNode(notebookTree.value, id);
  if (node?.kind === 'note') {
    void selectNotebookNote(id);
    return;
  }
  // 选中文件夹时清空右侧笔记并忽略仍在途的旧笔记请求
  notebookNoteSeq += 1;
  notebookNoteLoading.value = false;
  selectedNotebookNote.value = null;
}

async function selectNotebookNote(id: string): Promise<void> {
  notebookSidebarOpen.value = false;
  const seq = ++notebookNoteSeq;
  notebookNoteLoading.value = true;
  try {
    const result = await publicShareApi.notebookNote(token.value, id);
    if (seq !== notebookNoteSeq) return;
    selectedNotebookNote.value = result.note;
  } catch (err) {
    if (seq !== notebookNoteSeq) return;
    selectedNotebookNote.value = null;
    message.error((err as Error).message);
  } finally {
    if (seq === notebookNoteSeq) notebookNoteLoading.value = false;
  }
}

function goUp(index: number): void {
  scrollPageTop();
  fileNextCursor.value = null;
  void load(pathSegments.value.slice(0, index).join('/'));
}

function formatSize(size: number): string {
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`;
  if (size < 1024 * 1024 * 1024) return `${(size / 1024 / 1024).toFixed(1)} MB`;
  return `${(size / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

function formatDate(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function downloadUrl(relPath?: string): string {
  return publicShareApi.downloadUrl(token.value, relPath);
}

function expiryText(): string {
  const expiresAt = info.value?.share.expiresAt;
  return expiresAt ? `有效期至 ${formatDate(expiresAt)}` : '永久有效';
}

onBeforeUnmount(() => {
  if (noteFolderSearchTimer) {
    clearTimeout(noteFolderSearchTimer);
    noteFolderSearchTimer = null;
  }
});

onMounted(() => {
  applyMeta();
  void load('');
});
</script>

<template>
  <div ref="pageRoot" class="h-share-page">
    <main class="card" :class="{ wide: noteShare || notebookShare }">
      <header class="brand">
        <RouterLink to="/" class="brand-home" title="返回桌面" aria-label="返回桌面">
          <HavenLogo class="brand-logo" :src="logoPaw" aspect="286 / 101" label="Haven" />
        </RouterLink>
        <p>通过链接访问的内容</p>
        <div v-if="owner" class="owner">
          <img
            v-if="owner.avatar && !ownerAvatarFailed"
            :src="owner.avatar"
            class="h-avatar-transparent"
            alt=""
            @error="ownerAvatarFailed = true"
          />
          <span v-else class="owner-avatar">{{ ownerInitial }}</span>
          <span class="owner-name">{{ ownerName }}</span>
          <span v-if="ownerShowHandle" class="owner-username">@{{ owner.username }}</span>
        </div>
      </header>

      <p v-if="loading" class="hint">加载中…</p>

      <form v-else-if="needPassword" class="password" @submit.prevent="unlock()">
        <span class="lock"><IconLock /></span>
        <h2>这个分享需要密码</h2>
        <p class="hint">请输入分享者设置的访问密码。</p>
        <input
          v-model="password"
          type="password"
          placeholder="访问密码"
          autocomplete="current-password"
          autofocus
        />
        <p v-if="error" class="hint error">{{ error }}</p>
        <button type="submit" :disabled="unlocking || !password">
          {{ unlocking ? '验证中…' : '进入分享' }}
        </button>
      </form>

      <p v-else-if="error" class="hint error">{{ error }}</p>

      <template v-else-if="info">
        <!-- 文件 / 文件夹 -->
        <template v-if="fileShare">
          <div class="h-share-head">
            <div>
              <h2>{{ info.share.title }}</h2>
              <p class="meta">
                {{ info.share.kind === 'dir' ? '文件夹' : '文件' }} · {{ expiryText() }}
              </p>
            </div>
            <div class="h-share-actions">
              <button
                v-if="!isFileShare"
                class="save-btn"
                :class="{ on: showHidden }"
                :title="showHidden ? '隐藏以点开头的文件' : '显示隐藏文件'"
                :aria-label="showHidden ? '隐藏以点开头的文件' : '显示隐藏文件'"
                :aria-pressed="showHidden"
                @click="toggleShowHidden"
              >
                <IconEyeOff v-if="showHidden" />
                <IconEye v-else />
                {{ showHidden ? '不显示隐藏文件' : '显示隐藏文件' }}
              </button>
              <button
                v-if="!isOwnShare"
                class="save-btn"
                :disabled="fileSavingBusy"
                @click="saveSharedFile"
              >
                <IconSave />
                {{ saveLabel('保存到我的文件', 'file') }}
              </button>
              <a v-if="isFileShare" class="primary-btn" :href="downloadUrl()" download>
                <IconDownload />
                下载文件
              </a>
            </div>
          </div>

          <template v-if="!isFileShare">
            <nav class="crumbs">
              <button class="crumb" @click="goUp(0)">{{ info.share.title }}</button>
              <template v-for="(part, index) in pathSegments" :key="index">
                <span class="sep">/</span>
                <button class="crumb" @click="goUp(index + 1)">{{ part }}</button>
              </template>
            </nav>

            <VirtualList
              class="h-share-file-list"
              padding-right="1.5rem"
              :padding-top="shareListTopInset"
              :items="fileShare.entries"
              :item-size="fileRowSize"
              item-resizable
              key-field="relPath"
              height="min(56vh, 30rem)"
              :has-more="Boolean(fileNextCursor)"
              :loading-more="fileLoadingMore"
              :padding-bottom="6"
              @load-more="loadMoreFiles"
            >
              <template #default="{ item: entry }">
                <div class="row">
                  <button
                    v-if="entry.kind === 'dir'"
                    class="entry"
                    @click="openFolder(entry.relPath)"
                  >
                    <IconFolder class="entry-icon folder" />
                    <span class="entry-name">{{ entry.name }}</span>
                    <span class="entry-meta">文件夹</span>
                  </button>
                  <a v-else class="entry" :href="downloadUrl(entry.relPath)" download>
                    <IconFile class="entry-icon" />
                    <span class="entry-name">{{ entry.name }}</span>
                    <span class="entry-meta">{{ formatSize(entry.size) }}</span>
                    <IconDownload class="entry-download" />
                  </a>
                  <button
                    v-if="!isOwnShare"
                    class="entry-save"
                    :disabled="fileSavingBusy"
                    title="保存到我的文件"
                    aria-label="保存到我的文件"
                    @click="saveEntry(entry.relPath)"
                  >
                    <IconSave />
                  </button>
                </div>
              </template>

              <template #empty>
                <CatEmpty size="sm" text="这个文件夹是空的" hint="分享者还没有往这里放文件" />
              </template>
            </VirtualList>

            <p v-if="currentPath" class="back">
              <button class="link" @click="goUp(Math.max(0, pathSegments.length - 1))">
                <IconArrowLeft /> 返回上一级
              </button>
            </p>
          </template>
        </template>

        <!-- 笔记分类 -->
        <section v-else-if="notebookShare" class="notebook-share">
          <div class="h-share-head">
            <div class="nb-title">
              <button
                class="nb-toggle"
                title="笔记分类"
                aria-label="笔记分类"
                :aria-expanded="notebookSidebarOpen"
                @click="notebookSidebarOpen = !notebookSidebarOpen"
              >
                <IconPanelLeft />
              </button>
              <div>
                <h2>{{ notebookShare.notebook.name }}</h2>
                <p class="meta">笔记分类 · {{ expiryText() }}</p>
              </div>
            </div>
          </div>

          <div class="nb-layout">
            <div
              v-if="notebookSidebarOpen"
              class="nb-backdrop"
              @click="notebookSidebarOpen = false"
            />
            <aside
              id="notebook-tree"
              class="nb-side h-sidebar"
              :class="{ open: notebookSidebarOpen }"
            >
              <NVirtualList
                v-if="notebookRows.length > 0"
                ref="notebookListRef"
                class="nb-tree-list h-vl-inset-x"
                :style="{
                  '--nb-row-height': `${notebookRowSize}px`,
                  '--tree-row-height': `${notebookRowSize}px`,
                }"
                :items="notebookRows"
                :item-size="notebookRowSize"
                key-field="key"
                ignore-item-resize
                :padding-top="4"
                :padding-bottom="8"
              >
                <template #default="{ item: row }">
                  <PublicNoteTreeItem
                    v-if="row.type === 'node'"
                    :node="row.node"
                    :depth="row.depth"
                    :expanded="notebookExpanded"
                    :selected-id="selectedNotebookId"
                    @toggle="toggleNotebookNode"
                    @select="selectNotebookNode"
                  />
                  <TreeAutoLoad
                    v-else-if="row.type === 'more'"
                    :loading="Boolean(notebookLoading[row.parentKey])"
                    :style="{ paddingLeft: `${0.5 + row.depth * 0.875}rem` }"
                    @load="loadMoreNotebook(row.parentId)"
                  />
                  <p
                    v-else
                    class="nb-loading-row"
                    :style="{ paddingLeft: `${0.5 + row.depth * 0.875}rem` }"
                  >
                    加载中…
                  </p>
                </template>
              </NVirtualList>
              <CatEmpty
                v-else-if="!notebookLoading.root"
                size="xs"
                text="这个分类里还没有笔记"
                hint="这个分类还在等第一篇笔记"
              />
              <p v-else class="hint">加载中…</p>

              <BackToTop :container="notebookListContainer" />
            </aside>

            <div class="nb-main">
              <p v-if="notebookNoteLoading" class="hint">加载中…</p>
              <article v-else-if="selectedNotebookNote" class="nb-note">
                <h3>{{ selectedNotebookNote.title || '无标题笔记' }}</h3>
                <p class="meta">更新于 {{ formatDate(selectedNotebookNote.updatedAt) }}</p>
                <div class="tags">
                  <span v-for="tag in selectedNotebookNote.tags" :key="tag" class="tag"
                    >#{{ tag }}</span
                  >
                </div>
                <div
                  class="note-preview"
                  v-html="notebookNoteHtml"
                  @click="onPreviewImageClick"
                  @keydown="onPreviewImageKeydown"
                />
              </article>
              <p v-else class="hint">从左侧选择一篇笔记</p>
            </div>
          </div>
        </section>

        <!-- 笔记 -->
        <article v-else-if="noteShare" class="note">
          <div class="h-share-head">
            <div>
              <h2>{{ noteShare.note.title || '无标题笔记' }}</h2>
              <p class="meta">笔记 · 更新于 {{ formatDate(noteShare.note.updatedAt) }}</p>
            </div>
            <div class="h-share-actions">
              <button
                v-if="!isOwnShare"
                class="save-btn"
                :disabled="savingKind === 'note'"
                @click="openNoteSave"
              >
                <IconNotebookPen />
                {{ saveLabel('保存到我的笔记', 'note') }}
              </button>
            </div>
          </div>
          <div class="tags">
            <span v-for="tag in noteShare.note.tags" :key="tag" class="tag">#{{ tag }}</span>
          </div>
          <div
            class="note-preview"
            v-html="noteHtml"
            @click="onPreviewImageClick"
            @keydown="onPreviewImageKeydown"
          />
        </article>

        <!-- 书签分组 -->
        <section v-else-if="bookmarkShare" ref="bookmarkSectionRef" class="bookmarks">
          <div class="h-share-head">
            <div>
              <h2>{{ bookmarkShare.group.name }}</h2>
              <p class="meta">书签分组 · {{ bookmarkTotal }} 个书签 · {{ expiryText() }}</p>
            </div>
            <div class="h-share-actions">
              <button
                v-if="!isOwnShare"
                class="save-btn"
                :disabled="savingKind === 'bookmarks'"
                @click="openBookmarkSave()"
              >
                <IconBookmarkPlus />
                {{ saveLabel('保存分组', 'bookmarks') }}
              </button>
            </div>
          </div>

          <VirtualList
            class="h-share-bookmark-list"
            padding-right="1.5rem"
            :padding-top="shareListTopInset"
            :items="bookmarkRows"
            :item-size="bookmarkRowSize"
            :reset-key="bookmarkGridColumns"
            item-resizable
            key-field="key"
            height="min(56vh, 30rem)"
            :has-more="Boolean(bookmarkNextCursor)"
            :loading-more="bookmarkLoading"
            :load-error="bookmarkError"
            :padding-bottom="6"
            @load-more="loadMoreBookmarks"
          >
            <template #default="{ item: row }">
              <div
                class="bookmark-grid-row"
                :style="{
                  gridTemplateColumns: `repeat(${bookmarkGridColumns}, minmax(0, 1fr))`,
                  gap: `${bookmarkGridGap}px`,
                  paddingBottom: `${bookmarkGridGap}px`,
                }"
              >
                <article
                  v-for="bookmark in row.items"
                  :key="bookmark.id"
                  class="bookmark-card"
                  :title="bookmark.url"
                >
                  <a
                    class="bookmark-card-link"
                    :href="bookmark.url"
                    target="_blank"
                    rel="noopener noreferrer"
                    :aria-label="bookmark.title"
                  />
                  <div class="bookmark-card-top">
                    <img
                      v-if="bookmark.iconUrl && !imageFailed(bookmark.iconUrl)"
                      class="bookmark-card-icon"
                      :src="bookmark.iconUrl"
                      :alt="bookmark.title"
                      loading="lazy"
                      decoding="async"
                      referrerpolicy="no-referrer"
                      @error="markImageFailed(bookmark.iconUrl)"
                    />
                    <span v-else class="bookmark-card-icon blank"><IconBookmark /></span>

                    <div class="bookmark-card-meta">
                      <span class="bookmark-card-title">{{ bookmark.title }}</span>
                      <span class="bookmark-card-host">{{ hostOf(bookmark.url) }}</span>
                    </div>

                    <button
                      v-if="!isOwnShare"
                      class="bookmark-save"
                      :disabled="savingBookmarkId === bookmark.id"
                      title="保存到我的书签"
                      aria-label="保存到我的书签"
                      @click.stop="openBookmarkSave(bookmark.id)"
                    >
                      <IconBookmarkPlus />
                    </button>
                  </div>

                  <p v-if="bookmark.description" class="bookmark-card-desc">
                    {{ bookmark.description }}
                  </p>

                  <div v-if="bookmark.tags.length > 0" class="bookmark-card-tags">
                    <span v-for="tag in bookmark.tags" :key="tag" class="bookmark-card-tag"
                      >#{{ tag }}</span
                    >
                  </div>
                </article>
              </div>
            </template>

            <template #empty>
              <p v-if="bookmarkLoading" class="hint">加载中…</p>
              <CatEmpty v-else size="sm" text="这个分组里还没有书签" hint="分享者还没有添加书签" />
            </template>
          </VirtualList>
        </section>

        <!-- 歌单 -->
        <section v-else-if="playlistShare" class="playlist">
          <div class="h-share-head">
            <div>
              <h2>{{ playlistShare.playlist.name }}</h2>
              <p class="meta">
                歌单 · {{ playlistShare.tracks.length }} 首 · {{ expiryText() }}
                <template v-if="playlistMvCount"> · {{ playlistMvCount }} 个 MV</template>
              </p>
            </div>
            <div class="h-share-actions">
              <button
                v-if="!isOwnShare"
                class="save-btn"
                :disabled="savingKind === 'playlist'"
                @click="savePlaylist"
              >
                <IconListPlus />
                {{ saveLabel('保存到我的歌单', 'playlist') }}
              </button>
              <button
                v-if="!isOwnShare && playlistShare.playlist.visibility === 'public'"
                class="save-btn"
                :class="{ on: playlistFavorited }"
                :disabled="savingKind === 'favorite'"
                @click="favoritePlaylist"
              >
                <IconHeart />
                {{ playlistFavorited ? '取消收藏' : '收藏歌单' }}
              </button>
            </div>
          </div>

          <CatEmpty
            v-if="playlistShare.tracks.length === 0"
            size="sm"
            text="这个歌单还没有可播放的歌曲"
            hint="分享者还没有往歌单里加歌"
          />
          <SharePlaylistPlayer
            v-else
            :tracks="playlistShare.tracks"
            :can-save="!isOwnShare"
            :saving-track-id="savingTrackId"
            :load-lyrics="loadTrackLyrics"
            @save-track="saveTrack"
          />
        </section>
      </template>
    </main>

    <FormDialog v-model:show="noteSaveOpen" title="保存笔记" width="sm" mask-closable close-on-esc>
      <label class="save-field">
        <span>保存到</span>
        <FolderSelect
          v-model="noteTargetId"
          :nodes="noteFolderNodes"
          root-label="未分类（根目录）"
          :root-value="NOTE_SAVE_ROOT"
          :loading="noteFolderLoading"
          :remote="noteFolderRemote"
          :placeholder="noteFolderRemote ? '输入名称搜索分类…' : '选择目标分类'"
          @search="onNoteSaveFolderSearch"
        />
      </label>
      <template #footer>
        <FormActions
          submit-text="保存笔记"
          :loading="noteSaveBusy"
          @cancel="noteSaveOpen = false"
          @submit="confirmNoteSave"
        />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="bookmarkSaveOpen"
      :title="bookmarkSaveBookmarkId ? '保存书签' : '保存分组'"
      width="sm"
      mask-closable
      close-on-esc
    >
      <label class="save-field">
        <span>保存到</span>
        <FolderSelect
          v-model="bookmarkTargetId"
          :nodes="bookmarkSaveGroups"
          root-label="未分类"
          :root-value="BOOKMARK_SAVE_ROOT"
          :loading="bookmarkSaveLoading"
          placeholder="选择目标分组"
        />
      </label>
      <template #footer>
        <FormActions
          :submit-text="bookmarkSaveBookmarkId ? '保存书签' : '保存分组'"
          :loading="bookmarkSaveBusy"
          @cancel="bookmarkSaveOpen = false"
          @submit="confirmBookmarkSave"
        />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="musicSaveOpen"
      :title="musicSaveTrackId ? '保存单曲' : '保存歌单'"
      width="sm"
      mask-closable
      close-on-esc
    >
      <label class="save-field">
        <span>{{ musicSaveTrackId ? '保存到' : '目标歌单' }}</span>
        <FolderSelect
          v-model="musicTargetPlaylistId"
          :nodes="musicPlaylistNodes"
          :root-label="musicRootLabel"
          root-value=""
          search-placeholder="搜索歌单…"
          empty-text="没有匹配的歌单"
        />
      </label>
      <template #footer>
        <FormActions
          :submit-text="musicSaveTrackId ? '保存单曲' : '保存歌单'"
          :loading="musicSaveBusy"
          @cancel="musicSaveOpen = false"
          @submit="confirmMusicSave"
        />
      </template>
    </FormDialog>

    <ImageViewer
      v-if="imagePreviewOpen"
      :images="imagePreviewImages"
      :start="imagePreviewStart"
      @close="imagePreviewOpen = false"
    />

    <CaptchaDialog
      v-model:show="captchaOpen"
      description="该分享密码近期输错次数较多，请按缩略图的顺序依次点击图中的文字"
      submit-text="验证并进入"
      :loading="captchaSubmitting"
      :error="captchaError"
      :reload-key="captchaReloadKey"
      @submit="onCaptchaSubmit"
      @cancel="captchaError = ''"
      @clear-error="captchaError = ''"
    />
  </div>
</template>

<style scoped>
.h-share-page {
  display: flex;
  align-items: flex-start;
  justify-content: center;
  height: 100dvh;
  overflow-y: auto;
  padding: 4rem 1rem 2rem;
  background:
    radial-gradient(48rem 28rem at 50% -10%, var(--h-primary-soft), transparent 70%), var(--h-bg);
}

.card {
  width: min(94vw, 46rem);
  padding: 1.25rem 1.5rem 1.5rem;
  background: var(--h-panel);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius-lg);
  box-shadow: var(--h-shadow);
}

.card.wide {
  width: min(94vw, 60rem);
}

.brand {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0.25rem;
  padding-bottom: 0.875rem;
  border-bottom: 1px solid var(--h-border);
}

.brand-logo {
  width: 7rem;
}

.brand-home {
  display: inline-flex;
  border-radius: 0.375rem;
  transition:
    transform 0.15s ease,
    opacity 0.15s ease;
}

.brand-home:hover {
  opacity: 0.85;
  transform: translateY(-1px);
}

.brand-home:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 3px;
}

.brand p {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.owner {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
  margin-top: 0.125rem;
}

.owner img,
.owner-avatar {
  flex-shrink: 0;
  width: 1.5rem;
  height: 1.5rem;
  border-radius: 50%;
  object-fit: cover;
}

.owner-avatar {
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 0.625rem;
  font-weight: 600;
  color: var(--h-on-primary);
  background: var(--h-primary);
}

.owner-name {
  overflow: hidden;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.owner-username {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.h-share-head {
  display: flex;
  gap: 1rem;
  align-items: center;
  justify-content: space-between;
  padding: 1rem 0 0.75rem;
}

.h-share-head h2 {
  margin: 0;
  font-size: 1.0625rem;
  font-weight: 600;
  color: var(--h-text-strong);
  word-break: break-word;
}

.meta {
  margin: 0.1875rem 0 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.h-share-actions {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  justify-content: flex-end;
}

.save-field {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.save-btn {
  display: inline-flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.125rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.save-btn:hover:not(:disabled) {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.save-btn.on {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.save-btn:disabled {
  cursor: wait;
  opacity: 0.55;
}

.save-btn svg {
  width: 0.875rem;
  height: 0.875rem;
}

.primary-btn {
  display: inline-flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.125rem;
  padding: 0 0.875rem;
  font-size: 0.75rem;
  color: var(--h-on-primary);
  text-decoration: none;
  background: var(--h-primary);
  border-radius: 0.5rem;
}

.crumbs {
  display: flex;
  flex-wrap: wrap;
  gap: 0.125rem;
  align-items: center;
  padding: 0.5rem 0;
  border-top: 1px solid var(--h-border);
  border-bottom: 1px solid var(--h-border);
}

.crumb {
  padding: 0.125rem 0.375rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.crumb:hover {
  color: var(--h-primary);
  background: var(--h-hover);
}

.sep {
  font-size: 0.625rem;
  color: var(--h-text-dim);
  opacity: 0.5;
}

.list {
  display: flex;
  flex-direction: column;
  padding: 0.25rem 0;
}

.h-share-file-list,
.h-share-bookmark-list {
  /* 抵消卡片右内边距，让虚拟列表滚动条贴到卡片最右侧；顶部留白由列表内边距提供 */
  flex: none;
  margin-right: -1.5rem;
}

.row {
  display: flex;
  align-items: center;
  border-bottom: 1px solid color-mix(in oklab, var(--h-border) 55%, transparent);
}

.entry {
  display: flex;
  flex: 1;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
  height: 2.5rem;
  padding: 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text);
  text-decoration: none;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.entry-save {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  margin-right: 0.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.entry-save:hover:not(:disabled) {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.entry-save:disabled {
  cursor: wait;
  opacity: 0.45;
}

.entry:hover {
  background: var(--h-hover);
}

.entry-icon {
  flex-shrink: 0;
  color: var(--h-text-dim);
}

.entry-icon.folder {
  color: var(--h-primary);
}

.entry-name {
  flex: 1;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.entry-meta {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.entry-download {
  flex-shrink: 0;
  color: var(--h-primary);
}

.back {
  margin: 0.75rem 0 0;
}

.link {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
  padding: 0;
  font-size: 0.6875rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.hint {
  padding: 1.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.hint.error {
  color: var(--h-danger);
}

.password {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
  align-items: center;
  padding: 1.5rem 0 0.5rem;
}

.lock {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 3rem;
  height: 3rem;
  font-size: 1.25rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 50%;
}

.password h2 {
  margin: 0;
  font-size: 0.9375rem;
  color: var(--h-text-strong);
}

.password input {
  width: min(100%, 18rem);
  height: 2.25rem;
  padding: 0 0.75rem;
  font-size: 0.8125rem;
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
}

.password input:focus {
  border-color: var(--h-primary);
}

.password button {
  height: 2.25rem;
  padding: 0 1.25rem;
  font-size: 0.75rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
}

.password button:disabled {
  opacity: 0.5;
}

.tags {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  padding-bottom: 0.5rem;
}

.tag {
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 999px;
}

.note-preview {
  padding-top: 0.5rem;
  font-size: 0.8125rem;
  line-height: 1.75;
  color: var(--h-text);
  overflow-wrap: anywhere;
}

.note-preview :deep(h1),
.note-preview :deep(h2),
.note-preview :deep(h3) {
  margin: 1.25rem 0 0.5rem;
  color: var(--h-text-strong);
}

.note-preview :deep(a) {
  color: var(--h-primary);
}

.note-preview :deep(img) {
  max-width: 100%;
  border-radius: 0.5rem;
}

.note-preview :deep(img[data-original]) {
  cursor: zoom-in;
}

.note-preview :deep(img[data-external]) {
  cursor: pointer;
}

.note-preview :deep(img:focus-visible) {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 2px;
}

.note-preview :deep(pre) {
  padding: 0.75rem;
  overflow: auto;
  background: var(--h-surface-2);
  border-radius: 0.5rem;
}

.note-preview :deep(code) {
  padding: 0.0625rem 0.25rem;
  font-size: 0.75rem;
  background: var(--h-surface-2);
  border-radius: 0.25rem;
}

.note-preview :deep(blockquote) {
  padding-left: 0.75rem;
  margin: 0.75rem 0;
  color: var(--h-text-dim);
  border-left: 2px solid var(--h-primary-border);
}

.bookmark-grid-row {
  display: grid;
  box-sizing: border-box;
}

.bookmark-card {
  position: relative;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  gap: 0.625rem;
  padding: 0.875rem;
  overflow: hidden;
  cursor: pointer;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 0.0625rem 0.125rem rgba(0, 0, 0, 0.04);
  transition:
    border-color 0.15s ease,
    background 0.15s ease,
    box-shadow 0.15s ease;
}

.bookmark-card:hover,
.bookmark-card:focus-within {
  background: color-mix(in oklab, var(--h-surface) 92%, var(--h-primary) 3%);
  border-color: var(--h-primary-border);
  box-shadow: 0 0.625rem 1.5rem rgba(0, 0, 0, 0.12);
  z-index: 2;
}

/* 覆盖整张卡片的真实链接：保留键盘聚焦、中键 / 右键等原生链接能力 */
.bookmark-card-link {
  position: absolute;
  inset: 0;
  z-index: 1;
  border-radius: inherit;
}

.bookmark-card-link:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 2px;
}

.bookmark-card-top {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
}

.bookmark-card-icon {
  flex-shrink: 0;
  width: 2.25rem;
  height: 2.25rem;
  object-fit: contain;
  background: color-mix(in oklab, var(--h-surface) 18%, white 82%);
  border: 1px solid color-mix(in oklab, var(--h-border) 70%, white 30%);
  border-radius: 0.625rem;
}

.bookmark-card-icon.blank {
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 0.9375rem;
  color: var(--h-primary);
}

.bookmark-card-meta {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.bookmark-card-title,
.bookmark-card-host {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.bookmark-card-title {
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.bookmark-card-host {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.bookmark-save {
  position: relative;
  z-index: 2;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.bookmark-save:hover:not(:disabled) {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.bookmark-save:disabled {
  cursor: wait;
  opacity: 0.45;
}

.bookmark-save svg {
  width: 0.875rem;
  height: 0.875rem;
}

.bookmark-card-desc {
  display: -webkit-box;
  margin: 0;
  overflow: hidden;
  font-size: 0.75rem;
  line-height: 1.55;
  color: var(--h-text-dim);
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.bookmark-card-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem;
}

.bookmark-card-tag {
  padding: 0.0625rem 0.4375rem;
  font-size: 0.625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid color-mix(in oklab, var(--h-primary) 18%, transparent);
  border-radius: 999rem;
}

.notebook-share {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.nb-title {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  min-width: 0;
}

.nb-title > div {
  min-width: 0;
}

.nb-toggle {
  display: none;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
  transition:
    color 0.12s ease,
    background 0.12s ease,
    border-color 0.12s ease;
}

.nb-toggle:hover {
  color: var(--h-primary);
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

.nb-toggle svg {
  width: 1rem;
  height: 1rem;
}

.nb-backdrop {
  display: none;
}

.nb-layout {
  position: relative;
  display: grid;
  grid-template-columns: var(--h-sidebar-width) minmax(0, 1fr);
  gap: 1rem;
  height: 68vh;
  min-height: 22rem;
}

.nb-side {
  position: relative;
  height: 100%;
  max-height: 100%;
  overflow: hidden;
}

.nb-tree-list {
  --h-vl-padding-x: 0.375rem;
  flex: 1;
  min-height: 0;
}

/* “加载中”行必须和树节点一样高，虚拟列表才不会错位 */
.nb-loading-row {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  width: 100%;
  height: var(--nb-row-height, 1.875rem);
  padding: 0 0.375rem;
  margin: 0;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
  pointer-events: none;
}

.nb-main {
  min-width: 0;
  height: 100%;
  max-height: 100%;
  overflow-y: auto;
}

.nb-note h3 {
  margin: 0;
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

@media (max-width: 767px) {
  .h-share-page {
    padding: 1rem;
  }

  .h-share-head {
    flex-direction: column;
    align-items: flex-start;
  }

  .h-share-actions {
    justify-content: flex-start;
    width: 100%;
  }

  .nb-toggle {
    display: flex;
  }

  .nb-layout {
    grid-template-columns: 1fr;
    overflow: hidden;
  }

  .nb-side {
    position: absolute;
    top: 0;
    bottom: 0;
    left: 0;
    z-index: 20;
    width: var(--h-sidebar-compact-width);
    height: auto;
    max-height: none;
    padding: 0;
    overflow: hidden;
    overscroll-behavior: contain;
    border-right: 1px solid var(--h-border);
    border-bottom: 0;
    border-radius: 0;
    transform: translateX(-100%);
    transition: transform 0.2s ease;
  }

  .nb-side.open {
    transform: none;
  }

  .nb-backdrop {
    position: absolute;
    inset: 0;
    z-index: 15;
    display: block;
    background: rgba(0, 0, 0, 0.45);
  }
}
</style>
