<script setup lang="ts">
import { useElementSize, useEventListener } from '@vueuse/core';
import IconCheckCheck from '~icons/lucide/check-check';
import IconDownload from '~icons/lucide/download';
import IconArrowDown from '~icons/lucide/arrow-down';
import IconBell from '~icons/lucide/bell';
import IconBellOff from '~icons/lucide/bell-off';
import IconFile from '~icons/lucide/file';
import IconForward from '~icons/lucide/forward';
import IconImage from '~icons/lucide/image';
import IconListChecks from '~icons/lucide/list-checks';
import IconMic from '~icons/lucide/mic';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconMoreVertical from '~icons/lucide/more-vertical';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPaperclip from '~icons/lucide/paperclip';
import IconPencil from '~icons/lucide/pencil';
import IconPlay from '~icons/lucide/play';
import IconSearch from '~icons/lucide/search';
import IconSend from '~icons/lucide/send';
import IconSmile from '~icons/lucide/smile';
import IconSquare from '~icons/lucide/square';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUserMinus from '~icons/lucide/user-minus';
import IconUserPlus from '~icons/lucide/user-plus';
import IconUsers from '~icons/lucide/users';
import IconVibrate from '~icons/lucide/vibrate';
import IconX from '~icons/lucide/x';
import {
  NButton,
  NDatePicker,
  NDropdown,
  NVirtualList,
  useMessage,
  type DropdownOption,
  type VirtualListInst,
} from 'naive-ui';
import { usePendingSet } from '@/composables/usePendingSet';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue';

import {
  chatApi,
  chatFileDownloadUrl,
  chatFileUrl,
  chatPreview,
  type ChatUploadResult,
} from '@/api/chat';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import HighlightText from '@/components/HighlightText.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import { useAuthStore } from '@/stores/auth';
import { useWindowStore } from '@/stores/window';
import { useChatIntentStore } from '@/stores/chatIntent';
import { useNotificationStore } from '@/stores/notifications';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import type { ChatContact, ChatMessage, ChatUser } from '@/types/api';
import { useUploadStore } from '@/uploads/queue';
import { avatarOriginal, avatarThumb } from '@/utils/avatar';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { isPlayableVideo } from '@/utils/media';
import { BASE_FONT_SIZE } from '@/utils/rem';
import FriendsDialog from './FriendsDialog.vue';
import RemarkDialog from './RemarkDialog.vue';

const message = useMessage();
const dialog = useSafeDialog();
const auth = useAuthStore();
const chatIntent = useChatIntentStore();
const notifications = useNotificationStore();
const realtime = useRealtimeStore();
const settings = useSettingsStore();
const uploads = useUploadStore();
const windows = useWindowStore();

const me = computed(() => auth.user?.id ?? '');
const selfStealth = computed(() => auth.user?.stealth ?? false);
// 单聊只显示对方头像；以后做群聊时改成 true，双方都显示
const isGroupChat = computed(() => false);

const contacts = ref<ChatContact[]>([]);
const contactsLoading = ref(false);
const contactsLoadingMore = ref(false);
const contactFilter = ref('');
const contactQuery = ref('');
const contactsNextCursor = ref<string | null>(null);
const contactsTotal = ref(0);
const contactsListRef = ref<VirtualListInst | null>(null);
let contactsScrollTop = 0;
const pendingContactReorder = ref(false);
/** 虚拟列表 item-size 单位是 px，按当前界面缩放把 rem 行高换算成 px */
const contactItemSize = computed(() => 3.25 * BASE_FONT_SIZE * settings.scale);
const totalUnread = ref(0);

const CONTACTS_PAGE_SIZE = 200;
let contactLoadSeq = 0;
let contactReorderTimer: ReturnType<typeof setTimeout> | null = null;

const BATCH_LIMIT = 200;
const selectMode = ref(false);
const selectedContactIds = ref<string[]>([]);
const lastSelectedContactId = ref('');
const batchBusy = ref(false);
const checkedContacts = computed(() => new Set(selectedContactIds.value));
const selectedContacts = computed(() => {
  const ids = checkedContacts.value;
  return contacts.value.filter((contact) => ids.has(contact.id));
});
const selectedAllMuted = computed(
  () =>
    selectedContacts.value.length > 0 && selectedContacts.value.every((contact) => contact.muted),
);
const peer = ref<ChatContact | null>(null);
// 消息对象是不可变的，用 shallowRef 避免成千上万条消息全部变成深层响应式对象
const messages = shallowRef<ChatMessage[]>([]);
const imageViewerOpen = ref(false);
const imageViewerStart = ref(0);
const imageMessages = computed(() =>
  messages.value.filter((item) => item.type === 'image' && item.fileUrl),
);
const imageViewerImages = computed(() =>
  imageMessages.value.map((item) => ({
    src: chatFileUrl(item),
    name: item.name || '图片',
    downloadUrl: chatFileDownloadUrl(item),
  })),
);
const avatarViewerOpen = ref(false);
const avatarViewerImages = ref<ViewerImage[]>([]);
const loading = ref(false);
/** 正在切换勿扰模式的联系人 id */
const mutePending = usePendingSet<string>();
const messagesInitialLoading = computed(() => loading.value && messages.value.length === 0);
const messagesRefreshing = computed(() => loading.value && messages.value.length > 0);
const contactsInitialLoading = computed(() => contactsLoading.value && contacts.value.length === 0);
const headerRefreshing = computed(
  () => messagesRefreshing.value || (contactsLoading.value && contacts.value.length > 0),
);
const loadingOlder = ref(false);
const loadingNewer = ref(false);
const hasMore = ref(false);
const stickToBottom = ref(true);
const newMessageCount = ref(0);

/**
 * 分块窗口：DOM 里最多保留最近 WINDOW_SIZE 条消息。
 * 往上翻时按块加载更早的；窗口满了就从另一头裁掉。
 */
const WINDOW_SIZE = 200;
const hasNewer = ref(false);

/**
 * 不定高列表的 item-size 是「未测量行的估算高度」，真实高度交给 item-resizable 测量。
 *
 * 它要「略小于常见行高」：估得越小，新行进入视口时被测量后的高度跳变越大（滚动抖动）；
 * 但也不能超过多数行高，否则未测量行的累计高度会偏大，滚到底部时多出一段空白。
 * 单行消息含间距约 2.85rem，时间分隔符约 1.95rem，取 2.5rem 贴近常见行高又留出余量。
 */
const messageItemSize = computed(() => Math.round(2.5 * BASE_FONT_SIZE * settings.scale));

interface MessageListItem {
  id: string;
  kind: 'time' | 'message';
  createdAt: number;
  msg: ChatMessage;
}

/** 把时间分隔符和消息拍平成虚拟列表条目 */
const messageListItems = computed<MessageListItem[]>(() => {
  const items: MessageListItem[] = [];
  messages.value.forEach((msg, index) => {
    if (showTime(index)) {
      items.push({ id: `time-${msg.id}`, kind: 'time', createdAt: msg.createdAt, msg });
    }
    items.push({ id: msg.id, kind: 'message', createdAt: msg.createdAt, msg });
  });
  return items;
});

const messagesListRef = ref<{
  getScrollContainer: () => HTMLElement | null | undefined;
  scrollToKey: (key: string) => boolean;
  scrollToBottom: (smooth?: boolean) => Promise<void>;
} | null>(null);

/* 搜索 / 日期过滤 */
const searchOpen = ref(false);
const searchMode = ref(false);
const searchQuery = ref('');
const searchFrom = ref('');
const searchTo = ref('');
const searchRange = computed<[number, number] | null>({
  get() {
    const from = searchFrom.value ? new Date(`${searchFrom.value}T00:00:00`).getTime() : null;
    const to = searchTo.value ? new Date(`${searchTo.value}T00:00:00`).getTime() : null;
    if (from === null && to === null) return null;
    return [from ?? Date.now(), to ?? Date.now()] as [number, number];
  },
  set(value: [number, number] | null) {
    const format = (ts: number): string => {
      const date = new Date(ts);
      const pad = (n: number): string => String(n).padStart(2, '0');
      return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
    };
    searchFrom.value = value ? format(value[0]) : '';
    searchTo.value = value ? format(value[1]) : '';
  },
});
const searchResults = shallowRef<ChatMessage[]>([]);
const searchLoading = ref(false);
const searchLoadingMore = ref(false);
const searchHasMore = ref(false);
const searchCursor = ref<number | null>(null);

/* 多选撤回 / 转发 */
const selectionMode = ref(false);
const selectedIds = ref<string[]>([]);
const messageAnchor = ref<string | null>(null);
const selectedSet = computed(() => new Set(selectedIds.value));
const ownSelectedCount = computed(
  () => messages.value.filter((msg) => msg.mine && selectedSet.value.has(msg.id)).length,
);
const forwardOpen = ref(false);
const forwardTargetId = ref('');
const forwardFilter = ref('');
const forwardQuery = ref('');
const forwardResults = shallowRef<ChatContact[]>([]);
const forwardTotal = ref(0);
const forwardNextCursor = ref<string | null>(null);
const forwardLoading = ref(false);
const forwardLoadingMore = ref(false);
const forwardListRef = ref<VirtualListInst | null>(null);
/** .forward-row 行高约 2.625rem（1.75rem 头像 + 上下 padding + 边框），按缩放取整后通过样式变量同步 */
const forwardItemSize = computed(() => Math.round(2.625 * BASE_FONT_SIZE * settings.scale));
const forwardSearchInput = ref<{ focus: () => void }>();
const FORWARD_PAGE_SIZE = 200;
let forwardLoadSeq = 0;
const forwarding = ref(false);

const chatMoreOptions = computed<DropdownOption[]>(() => [
  { key: 'search', label: '搜索消息' },
  { key: 'select', label: selectionMode.value ? '退出多选' : '多选消息' },
  dividerOption('divider-clear'),
  { ...dangerOption('清空聊天', 'clear'), disabled: messages.value.length === 0 },
]);

const friendsOpen = ref(false);
const friendsTab = ref<'add' | 'requests'>('add');
const requestCount = ref(0);
const remarkOpen = ref(false);

const draft = ref('');
let draftTimer: ReturnType<typeof setTimeout> | null = null;
let pendingDraft: { peerId: string; content: string } | null = null;
let applyingDraft = false;
let selectSeq = 0;
const emojiOpen = ref(false);
const sending = ref(false);

/** 附件走断点续传，这里显示当前文件进度 */
const imageInput = ref<HTMLInputElement>();
const fileInput = ref<HTMLInputElement>();
const composerInput = ref<HTMLTextAreaElement>();

const recording = ref(false);
const recordSeconds = ref(0);
let recorder: MediaRecorder | null = null;
let recordChunks: Blob[] = [];
let recordStartedAt = 0;
let recordTimer: ReturnType<typeof setInterval> | null = null;
let recordCancelled = false;

const playingVoice = ref('');
let voiceAudio: HTMLAudioElement | null = null;

const root = ref<HTMLElement>();
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const contactsOpen = ref(false);

const EMOJIS = [
  '😀',
  '😄',
  '😊',
  '😉',
  '😍',
  '😘',
  '😎',
  '🤔',
  '😅',
  '😂',
  '🤣',
  '🥲',
  '😇',
  '🙂',
  '🙃',
  '😌',
  '😏',
  '😴',
  '😪',
  '😜',
  '🤪',
  '🤨',
  '🧐',
  '🤓',
  '😭',
  '😢',
  '😤',
  '😠',
  '😡',
  '🤯',
  '🥳',
  '🤗',
  '🤭',
  '🤫',
  '🫡',
  '🫠',
  '🫢',
  '😱',
  '😨',
  '😰',
  '👍',
  '👎',
  '👏',
  '🙌',
  '🙏',
  '🤝',
  '💪',
  '👌',
  '✌️',
  '🤞',
  '👋',
  '🤙',
  '🫶',
  '❤️',
  '🧡',
  '💛',
  '💚',
  '💙',
  '💜',
  '🖤',
  '🤍',
  '💔',
  '💕',
  '💖',
  '💗',
  '💘',
  '💝',
  '✨',
  '🔥',
  '🎉',
  '🎊',
  '🎁',
  '🎈',
  '🌸',
  '🌹',
  '🌻',
  '🌈',
  '☀️',
  '🌙',
  '⭐',
  '⚡',
  '❄️',
  '🍀',
  '🍎',
  '🍉',
  '🍓',
  '🍕',
  '🍔',
  '🍟',
  '🍜',
  '🍣',
  '🍰',
  '☕',
  '🍵',
  '🍺',
  '🥂',
  '🐶',
  '🐱',
  '🐼',
  '🐰',
  '🦊',
  '🐻',
  '🐨',
  '🐯',
  '🦁',
  '🐸',
  '🐵',
  '🐧',
  '🐤',
  '🦄',
  '✅',
  '❌',
  '⚠️',
  '❓',
  '❗',
  '💡',
  '📌',
  '📎',
  '📷',
  '🎵',
];

interface TextSegment {
  type: 'text' | 'link';
  text: string;
  href?: string;
}

const LINK_PATTERN =
  /((?:https?:\/\/|www\.)[^\s<>"']+|[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}|(?:\+?\d{1,3}[\s-]?)?(?:\(\d{2,4}\)[\s-]?|\d{2,4}[\s-]?)?\d{3,4}[\s-]?\d{4})/gi;

/** 文本里的网址 / 邮箱 / 电话转成可在新标签页打开的链接 */
function linkifyText(content: string): TextSegment[] {
  const segments: TextSegment[] = [];
  let last = 0;
  const matcher = new RegExp(LINK_PATTERN.source, 'gi');

  for (const match of content.matchAll(matcher)) {
    const raw = match[0].replace(/[.,!?;:，。！？；：、)\]}）】]+$/g, '');
    const index = match.index ?? 0;
    if (!raw) continue;

    if (index > last) segments.push({ type: 'text', text: content.slice(last, index) });

    let href = '';
    if (/^https?:\/\//i.test(raw)) href = raw;
    else if (/^www\./i.test(raw)) href = `https://${raw}`;
    else if (raw.includes('@')) href = `mailto:${raw}`;
    else href = `tel:${raw.replace(/[^\d+]/g, '')}`;

    segments.push({ type: 'link', text: raw, href });
    last = index + raw.length;
  }

  if (last < content.length) segments.push({ type: 'text', text: content.slice(last) });
  return segments.length > 0 ? segments : [{ type: 'text', text: content }];
}

const MAX_COMPOSER_HEIGHT_REM = 8;

function autoResizeInput(): void {
  const input = composerInput.value;
  if (!input) return;

  input.style.height = 'auto';
  const rootSize = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
  const maxHeight = rootSize * MAX_COMPOSER_HEIGHT_REM;
  input.style.height = `${Math.min(input.scrollHeight, maxHeight)}px`;
  input.style.overflowY = input.scrollHeight > maxHeight ? 'auto' : 'hidden';
}

function setContactDraft(peerId: string, content: string): void {
  contacts.value = contacts.value.map((contact) =>
    contact.id === peerId ? { ...contact, draft: content } : contact,
  );
  if (peer.value?.id === peerId) peer.value = { ...peer.value, draft: content };
}

async function persistDraft(): Promise<void> {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }

  const pending = pendingDraft;
  pendingDraft = null;
  if (!pending) return;

  try {
    const result = await chatApi.saveDraft(pending.peerId, pending.content);
    setContactDraft(pending.peerId, result.content);
  } catch {
    // 草稿保存失败不打断输入
  }
}

function scheduleDraftSave(): void {
  if (!peer.value) return;
  pendingDraft = { peerId: peer.value.id, content: draft.value };
  if (draftTimer) clearTimeout(draftTimer);
  draftTimer = setTimeout(() => void persistDraft(), 400);
}

async function flushDraft(): Promise<void> {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
  await persistDraft();
}

watch(draft, () => {
  autoResizeInput();
  if (applyingDraft) {
    applyingDraft = false;
    return;
  }
  scheduleDraftSave();
});

async function loadContacts(autoSelect = true, append = false): Promise<void> {
  if (!append && contactReorderTimer) {
    clearTimeout(contactReorderTimer);
    contactReorderTimer = null;
  }
  const seq = ++contactLoadSeq;
  if (append) contactsLoadingMore.value = true;
  else contactsLoading.value = true;

  try {
    const page = await chatApi.contacts({
      pageSize: CONTACTS_PAGE_SIZE,
      q: contactQuery.value,
      cursor: append ? (contactsNextCursor.value ?? undefined) : undefined,
    });
    // 只接受最后一次请求的结果，避免快速搜索或续页时旧结果覆盖新结果
    if (seq !== contactLoadSeq) return;

    if (append) {
      const known = new Set(contacts.value.map((contact) => contact.id));
      contacts.value = [
        ...contacts.value,
        ...page.items.filter((contact) => !known.has(contact.id)),
      ];
    } else {
      contacts.value = page.items;
      pendingContactReorder.value = false;
    }
    contactsTotal.value = page.total;
    contactsNextCursor.value = page.nextCursor;

    const current = peer.value
      ? contacts.value.find((contact) => contact.id === peer.value?.id)
      : undefined;
    if (current) {
      peer.value = current;
    } else if (!append && autoSelect && !peer.value && !contactQuery.value) {
      const preferred = contacts.value.find((contact) => contact.self) ?? contacts.value[0];
      if (preferred) await selectContact(preferred);
    }
  } catch (error) {
    if (seq === contactLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === contactLoadSeq) {
      contactsLoading.value = false;
      contactsLoadingMore.value = false;
    }
  }
}

/**
 * 断线重连后同步第一页数据：只更新已有联系人和补上新的会话，
 * 不丢弃已加载的分页，也不改变当前滚动位置。
 */
async function refreshContactsInPlace(): Promise<void> {
  if (contacts.value.length === 0) {
    await loadContacts();
    return;
  }
  // 有正在进行的加载时以它为准，避免两套结果互相覆盖
  if (contactsLoading.value || contactsLoadingMore.value) return;

  const seq = contactLoadSeq;
  try {
    const page = await chatApi.contacts({ pageSize: CONTACTS_PAGE_SIZE, q: contactQuery.value });
    if (seq !== contactLoadSeq) return;

    contactsTotal.value = page.total;
    const freshById = new Map(page.items.map((contact) => [contact.id, contact]));
    contacts.value = contacts.value.map((contact) => {
      const fresh = freshById.get(contact.id);
      if (!fresh) return contact;
      // 本地尚未保存的草稿优先保留
      return { ...fresh, draft: contact.draft || fresh.draft };
    });

    const known = new Set(contacts.value.map((contact) => contact.id));
    const missing = page.items.filter((contact) => !known.has(contact.id));
    if (missing.length > 0) {
      // 新出现的会话追加在末尾，不把正在阅读的内容顶下去
      contacts.value = [...contacts.value, ...missing];
      if (contactsScrollTop <= 8) reorderContacts();
      else pendingContactReorder.value = true;
    }

    const current = peer.value
      ? contacts.value.find((contact) => contact.id === peer.value?.id)
      : undefined;
    if (current) peer.value = current;
  } catch {
    // 后台刷新失败不打扰
  }
}

/**
 * 本地按最后一条消息时间重排好友列表（文件传输助手固定在最前）。
 * 只调整已加载的数据，不重新请求，也不改变滚动位置。
 */
function reorderContacts(): void {
  const self = contacts.value.find((contact) => contact.self);
  const others = contacts.value
    .filter((contact) => !contact.self)
    .sort(
      (a, b) =>
        (b.lastMessage?.createdAt ?? 0) - (a.lastMessage?.createdAt ?? 0) ||
        a.id.localeCompare(b.id),
    );
  contacts.value = self ? [self, ...others] : others;
  pendingContactReorder.value = false;
}

function reorderContactsSoon(delay = 200): void {
  if (contactReorderTimer) clearTimeout(contactReorderTimer);
  contactReorderTimer = setTimeout(() => {
    contactReorderTimer = null;
    reorderContacts();
  }, delay);
}

function applyContactSearch(): void {
  contactQuery.value = contactFilter.value.trim();
  contactsNextCursor.value = null;
  clearContactSelection();
  contactsScrollTop = 0;
  contactsListRef.value?.scrollTo({ position: 'top' });
  void loadContacts();
}

interface HighlightPart {
  text: string;
  mark: boolean;
}

function highlightParts(text: string): HighlightPart[] {
  const keyword = contactQuery.value.trim();
  if (!keyword) return [{ text, mark: false }];

  const lower = text.toLowerCase();
  const needle = keyword.toLowerCase();
  const parts: HighlightPart[] = [];
  let from = 0;

  while (from < text.length) {
    const index = lower.indexOf(needle, from);
    if (index < 0) break;
    if (index > from) parts.push({ text: text.slice(from, index), mark: false });
    parts.push({ text: text.slice(index, index + needle.length), mark: true });
    from = index + needle.length;
  }

  if (parts.length === 0) return [{ text, mark: false }];
  if (from < text.length) parts.push({ text: text.slice(from), mark: false });
  return parts;
}

function onContactsScroll(event: Event): void {
  const element = event.target as HTMLElement | null;
  if (!element) return;
  contactsScrollTop = element.scrollTop;

  if (
    pendingContactReorder.value &&
    !contactsLoading.value &&
    !contactsLoadingMore.value &&
    element.scrollTop <= 8
  ) {
    // 已经在顶部，直接按本地数据重排，无需重拉
    reorderContacts();
    return;
  }

  const distanceToBottom = element.scrollHeight - element.scrollTop - element.clientHeight;
  if (
    distanceToBottom <= 120 &&
    !contactsLoading.value &&
    !contactsLoadingMore.value &&
    contactsNextCursor.value
  ) {
    void loadContacts(false, true);
  }
}

function jumpToLatestContacts(): void {
  clearContactSelection();
  contactsScrollTop = 0;
  contactsListRef.value?.scrollTo({ position: 'top' });
  reorderContacts();
}

async function refreshTotalUnread(): Promise<void> {
  try {
    totalUnread.value = await chatApi.unread();
  } catch {
    // 未登录或网络异常时忽略
  }
}

/* ---------------------------- 好友批量操作 ---------------------------- */

function toggleSelectMode(): void {
  selectMode.value = !selectMode.value;
  if (!selectMode.value) clearContactSelection();
}

function clearContactSelection(): void {
  selectedContactIds.value = [];
  lastSelectedContactId.value = '';
}

function toggleContactSelection(id: string): void {
  const index = selectedContactIds.value.indexOf(id);
  if (index >= 0) {
    selectedContactIds.value = selectedContactIds.value.filter((item) => item !== id);
    return;
  }
  if (selectedContactIds.value.length >= BATCH_LIMIT) {
    message.warning(`一次最多选择 ${BATCH_LIMIT} 位好友`);
    return;
  }
  selectedContactIds.value = [...selectedContactIds.value, id];
}

/** Shift 连选的区间按当前已加载的联系人顺序计算，最多 200 人 */
function selectContactRange(fromId: string, toId: string): void {
  const ids = contacts.value.filter((contact) => !contact.self).map((contact) => contact.id);
  const start = ids.indexOf(fromId);
  const end = ids.indexOf(toId);
  if (start < 0 || end < 0) {
    toggleContactSelection(toId);
    return;
  }

  const [from, to] = start <= end ? [start, end] : [end, start];
  const next = new Set(selectedContactIds.value);
  let limited = false;
  for (const id of ids.slice(from, to + 1)) {
    if (next.size >= BATCH_LIMIT) {
      limited = true;
      break;
    }
    next.add(id);
  }
  if (limited) message.warning(`一次最多选择 ${BATCH_LIMIT} 位好友`);

  selectedContactIds.value = [...next];
  lastSelectedContactId.value = toId;
}

function onContactClick(contact: ChatContact, event: MouseEvent): void {
  const quickSelect = event.ctrlKey || event.metaKey || event.shiftKey;

  if (!selectMode.value && !quickSelect) {
    void selectContact(contact);
    return;
  }

  // 自己的会话不参与多选；在选择模式外仍按普通点击处理
  if (contact.self) {
    if (!selectMode.value) void selectContact(contact);
    return;
  }

  if (!selectMode.value) selectMode.value = true;

  if (event.shiftKey && lastSelectedContactId.value) {
    selectContactRange(lastSelectedContactId.value, contact.id);
  } else {
    toggleContactSelection(contact.id);
    lastSelectedContactId.value = contact.id;
  }
}

async function markEverythingRead(): Promise<void> {
  if (totalUnread.value === 0 || batchBusy.value) return;

  batchBusy.value = true;
  try {
    await chatApi.markAllRead();
    contacts.value = contacts.value.map((contact) =>
      contact.unread > 0 ? { ...contact, unread: 0 } : contact,
    );
    if (peer.value && peer.value.unread > 0) peer.value = { ...peer.value, unread: 0 };
    totalUnread.value = 0;
    message.success('已全部标记为已读');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = false;
  }
}

async function toggleSelectedMuted(): Promise<void> {
  const ids = [...selectedContactIds.value];
  if (ids.length === 0 || batchBusy.value) return;

  const muted = !selectedAllMuted.value;
  batchBusy.value = true;
  try {
    const result = await chatApi.setFriendsMutedBatch(ids, muted);
    const target = new Set(ids);
    contacts.value = contacts.value.map((contact) =>
      target.has(contact.id) ? { ...contact, muted } : contact,
    );
    if (peer.value && target.has(peer.value.id)) peer.value = { ...peer.value, muted };
    message.success(`${muted ? '已开启' : '已关闭'}勿扰（${result.updated} 位好友）`);
    clearContactSelection();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = false;
  }
}

function removeSelectedContacts(): void {
  const ids = selectedContactIds.value.filter((id) => id !== me.value);
  if (ids.length === 0 || batchBusy.value) return;

  dialog.warning({
    title: '批量删除好友',
    content: `将删除选中的 ${ids.length} 位好友，双方聊天记录会一起清空，此操作不可恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchBusy.value = true;
      const target = new Set(ids);
      try {
        const result = await chatApi.removeFriendsBatch(ids);
        contacts.value = contacts.value.filter((contact) => !target.has(contact.id));
        contactsTotal.value = Math.max(0, contactsTotal.value - result.removed);
        if (peer.value && target.has(peer.value.id)) {
          peer.value = null;
          messages.value = [];
          hasMore.value = false;
        }
        clearContactSelection();
        selectMode.value = false;
        // 本地已移除选中的好友，重拉整表会让分页退回首屏并丢失滚动位置
        await Promise.all([loadRequestCount(), refreshTotalUnread()]);
        message.success(`已删除 ${result.removed} 位好友`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        batchBusy.value = false;
      }
    },
  });
}

let requestCountPromise: Promise<void> | null = null;

function loadRequestCount(): Promise<void> {
  if (requestCountPromise) return requestCountPromise;
  requestCountPromise = chatApi
    .friendRequests()
    .then((requests) => {
      requestCount.value = requests.incoming.length;
    })
    .catch(() => {
      // 未登录或网络异常时静默，不影响聊天主流程
    })
    .finally(() => {
      requestCountPromise = null;
    });
  return requestCountPromise;
}

function openFriends(tab: 'add' | 'requests'): void {
  friendsTab.value = tab;
  friendsOpen.value = true;
  if (tab === 'requests') void notifications.markKind('friend');
}

const remarkTarget = ref<ChatContact | null>(null);
const profileContact = ref<ChatContact | null>(null);
const profileOpen = ref(false);

function openFriendProfile(contact: ChatContact): void {
  if (contact.self) return;
  profileContact.value = contact;
  profileOpen.value = true;
}

function chatFromProfile(): void {
  const contact = profileContact.value;
  profileOpen.value = false;
  if (contact) void selectContact(contact);
}

function remarkFromProfile(): void {
  const contact = profileContact.value;
  if (!contact) return;
  profileOpen.value = false;
  openRemark(contact);
}

function removeFromProfile(): void {
  const contact = profileContact.value;
  if (!contact) return;
  profileOpen.value = false;
  removeFriend(contact);
}

function openRemark(contact: ChatContact | null = peer.value): void {
  if (!contact || contact.self) return;
  remarkTarget.value = contact;
  remarkOpen.value = true;
}

async function toggleMuted(contact: ChatContact | null = peer.value): Promise<void> {
  const target = contact;
  if (!target || target.self || !mutePending.start(target.id)) return;

  const muted = !target.muted;
  const apply = (item: ChatContact, value: boolean): ChatContact => ({
    ...item,
    muted: value,
  });

  contacts.value = contacts.value.map((item) =>
    item.id === target.id ? apply(item, muted) : item,
  );
  if (peer.value?.id === target.id) peer.value = apply(peer.value, muted);
  if (profileContact.value?.id === target.id) {
    profileContact.value = apply(profileContact.value, muted);
  }

  try {
    await chatApi.setFriendMuted(target.id, muted);
    message.success(muted ? '已开启勿扰模式' : '已关闭勿扰模式');
  } catch (error) {
    contacts.value = contacts.value.map((item) =>
      item.id === target.id ? apply(item, target.muted) : item,
    );
    if (peer.value?.id === target.id) peer.value = apply(peer.value, target.muted);
    if (profileContact.value?.id === target.id) {
      profileContact.value = apply(profileContact.value, target.muted);
    }
    message.error((error as Error).message);
  } finally {
    mutePending.finish(target.id);
  }
}

function applyRemark(contact: ChatContact, remark: string): ChatContact {
  return {
    ...contact,
    remark,
    displayName: remark || contact.nickname || contact.username,
  };
}

function saveRemark(remark: string): void {
  const target = remarkTarget.value;
  if (!target) return;

  contacts.value = contacts.value.map((contact) =>
    contact.id === target.id ? applyRemark(contact, remark) : contact,
  );
  if (peer.value?.id === target.id) peer.value = applyRemark(peer.value, remark);
  if (profileContact.value?.id === target.id) {
    profileContact.value = applyRemark(profileContact.value, remark);
  }
}

/** 本地构造撤回 / 清空后的会话预览，和服务端列表里的占位消息保持一致 */
function threadPreviewMessage(
  kind: 'recalled' | 'cleared',
  content: string,
  fromId: string,
  createdAt: number,
): ChatMessage {
  return {
    id: `thread:${kind}`,
    fromId,
    toId: me.value,
    type: 'text',
    content,
    fileUrl: '',
    thumbUrl: '',
    size: 0,
    name: '',
    duration: 0,
    createdAt,
    mine: fromId === me.value,
  };
}

/** 新好友的本地联系人数据：还没聊过天，按创建顺序排在已加载列表末尾 */
function contactFromUser(user: ChatUser): ChatContact {
  return {
    id: user.id,
    username: user.username,
    displayName: user.displayName,
    nickname: user.displayName,
    remark: '',
    avatar: user.avatar,
    online: user.online,
    self: user.id === me.value,
    muted: false,
    unread: 0,
    draft: '',
    lastMessage: null,
  };
}

/** 添加好友 / 对方同意申请时只改本地列表，不重新拉取联系人 */
function upsertContact(user: ChatUser): void {
  const existing = contacts.value.find((contact) => contact.id === user.id);
  if (existing) {
    patchContact(user.id, {
      username: user.username,
      nickname: user.displayName,
      displayName: existing.remark || user.displayName,
      avatar: user.avatar,
      online: user.online,
    });
    return;
  }

  const keyword = contactQuery.value.trim().toLowerCase();
  if (
    keyword &&
    !user.username.toLowerCase().includes(keyword) &&
    !user.displayName.toLowerCase().includes(keyword)
  ) {
    return;
  }

  contacts.value = [...contacts.value, contactFromUser(user)];
  contactsTotal.value += 1;
}

async function onFriendsChanged(friend?: ChatUser): Promise<void> {
  if (friend) upsertContact(friend);
  await loadRequestCount();
}

/** 从通知中心点进来时，定位到指定好友或「新的朋友」 */
async function applyChatIntent(): Promise<void> {
  const target = chatIntent.intent;
  if (!target) return;
  chatIntent.consume(target.token);

  if (target.tab) {
    openFriends(target.tab);
    return;
  }

  // 已经在看这个好友时不要重新加载，否则会把上滑查历史的人拉回底部
  if (target.peerId && peer.value?.id === target.peerId) return;

  if (!target.peerId) return;
  let contact = contacts.value.find((item) => item.id === target.peerId);
  if (!contact) {
    try {
      contact = await chatApi.contact(target.peerId);
    } catch {
      contact = undefined;
    }
  }
  if (contact) await selectContact(contact);
}

watch(
  () => chatIntent.intent?.token,
  () => void applyChatIntent(),
);

function removeFriend(contact: ChatContact | null = peer.value): void {
  const target = contact;
  if (!target || target.self) return;

  dialog.warning({
    title: '删除朋友',
    content: `删除后你和 ${target.displayName} 的好友关系会解除，双方聊天记录也会全部清空。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await chatApi.removeFriend(target.id);
        contacts.value = contacts.value.filter((contact) => contact.id !== target.id);
        contactsTotal.value = Math.max(0, contactsTotal.value - 1);
        if (peer.value?.id === target.id) {
          peer.value = null;
          messages.value = [];
          hasMore.value = false;
        }
        message.success('已删除朋友，聊天记录已清空');
        // 只做本地移除，不要整表重拉：重拉会退回到第一页，滚动位置会突然上跳
        await Promise.all([loadRequestCount(), refreshTotalUnread()]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

async function selectContact(contact: ChatContact): Promise<void> {
  const seq = ++selectSeq;
  const switching = peer.value?.id !== contact.id;

  if (switching && peer.value) {
    pendingDraft = { peerId: peer.value.id, content: draft.value };
    await flushDraft();
  }
  if (seq !== selectSeq) return;

  let nextDraft = contact.draft ?? '';
  if (switching) {
    try {
      nextDraft = (await chatApi.draft(contact.id)).content;
    } catch {
      // 获取失败就退回联系人列表里的草稿
    }
    if (seq !== selectSeq) return;
  }

  peer.value = contact;
  messages.value = [];
  hasMore.value = false;
  hasNewer.value = false;
  loading.value = true;
  stickToBottom.value = true;
  newMessageCount.value = 0;
  contactsOpen.value = false;
  searchOpen.value = false;
  searchMode.value = false;
  searchResults.value = [];
  selectionMode.value = false;
  selectedIds.value = [];

  if (switching) {
    if (draft.value !== nextDraft) {
      applyingDraft = true;
      draft.value = nextDraft;
    } else {
      draft.value = nextDraft;
    }
    void nextTick(autoResizeInput);
  }

  try {
    const loaded = await chatApi.messages(contact.id, { limit: 50 });
    if (seq !== selectSeq) return;

    messages.value = loaded.slice(-WINDOW_SIZE);
    hasMore.value = loaded.length >= 50;
    hasNewer.value = false;
    await chatApi.read(contact.id).catch(() => undefined);
    contact.unread = 0;
    void refreshTotalUnread();
    void notifications.markRef('chat', contact.id);
    scrollToBottom();
    void nextTick(autoResizeInput);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (seq === selectSeq) loading.value = false;
  }
}

interface MessageAnchor {
  id: string;
  offset: number;
}

/** 记录视口顶部第一条消息的屏幕偏移，prepend/裁剪后用它把内容钉回原位 */
function captureMessageAnchor(): MessageAnchor | null {
  const el = messagesListRef.value?.getScrollContainer() ?? null;
  if (!el) return null;
  const top = el.getBoundingClientRect().top;
  for (const row of el.querySelectorAll<HTMLElement>('[data-msg-id]')) {
    const rect = row.getBoundingClientRect();
    if (rect.bottom <= top + 1) continue;
    return { id: row.dataset.msgId ?? '', offset: rect.top - top };
  }
  return null;
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    if (typeof requestAnimationFrame !== 'function') {
      setTimeout(resolve, 0);
      return;
    }
    requestAnimationFrame(() => resolve());
  });
}

async function restoreMessageAnchor(anchor: MessageAnchor): Promise<void> {
  if (!anchor.id) return;
  await nextTick();

  let el = messagesListRef.value?.getScrollContainer() ?? null;
  if (!el) return;
  let row = el.querySelector<HTMLElement>(`[data-vl-key="${anchor.id}"]`);

  // 锚点还在渲染范围里时直接按像素修正；否则先滚到锚点再等它出现
  if (!row) {
    messagesListRef.value?.scrollToKey(anchor.id);
    for (let attempt = 0; attempt < 5 && !row; attempt += 1) {
      await nextFrame();
      el = messagesListRef.value?.getScrollContainer() ?? null;
      if (!el) return;
      row = el.querySelector<HTMLElement>(`[data-vl-key="${anchor.id}"]`);
    }
  }
  if (!row) return;

  for (let pass = 0; pass < 6; pass += 1) {
    const current = row.getBoundingClientRect().top - el.getBoundingClientRect().top;
    const delta = current - anchor.offset;
    if (Math.abs(delta) <= 0.5) return;
    el.scrollTop = Math.max(0, el.scrollTop + delta);
    await nextFrame();
    await nextFrame();
    el = messagesListRef.value?.getScrollContainer() ?? null;
    if (!el) return;
    row = el.querySelector<HTMLElement>(`[data-vl-key="${anchor.id}"]`);
    if (!row) return;
  }
}

async function loadOlder(): Promise<void> {
  if (!peer.value || messages.value.length === 0 || loadingOlder.value) return;
  const before = messages.value[0]?.createdAt;
  if (!before) return;

  loadingOlder.value = true;
  // 先等两帧让虚拟列表把视口同步到当前 scrollTop，再记录锚点
  await nextFrame();
  await nextFrame();
  const anchor = captureMessageAnchor();

  try {
    const older = await chatApi.messages(peer.value.id, { before, limit: 50 });
    if (older.length === 0) {
      hasMore.value = false;
      return;
    }

    const next = [...older, ...messages.value];
    if (next.length > WINDOW_SIZE) {
      messages.value = next.slice(0, WINDOW_SIZE);
      hasNewer.value = true;
    } else {
      messages.value = next;
    }
    hasMore.value = older.length >= 50;

    // 插入到顶部后把原来视口顶部的消息钉回原位，不跳回顶部
    if (anchor) await restoreMessageAnchor(anchor);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingOlder.value = false;
  }
}

/**
 * 向下自动加载：取窗口最后一条之后的消息。
 * 调用前用户已经在底部，加载后继续贴底。
 */
let newerCooldown = false;
let suppressAutoLoad = false;
async function loadNewer(): Promise<void> {
  const target = peer.value;
  if (!target || loadingNewer.value || !hasNewer.value) return;
  const after = messages.value.at(-1)?.createdAt;
  if (!after) return;

  loadingNewer.value = true;
  newerCooldown = true;
  try {
    const newer = await chatApi.messages(target.id, { after, limit: 50 });
    if (peer.value?.id !== target.id) return;

    if (newer.length === 0) {
      hasNewer.value = false;
      return;
    }

    messages.value = [...messages.value, ...newer];
    hasNewer.value = newer.length >= 50;

    // 追加在下方不会影响当前视野；窗口满了从顶部裁掉并做锚定
    if (messages.value.length > WINDOW_SIZE) {
      await trimTop(messages.value.length - WINDOW_SIZE);
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingNewer.value = false;
    window.setTimeout(() => {
      newerCooldown = false;
    }, 350);
  }
}

function scrollToBottom(smooth = false): void {
  stickToBottom.value = true;
  newMessageCount.value = 0;

  const settle = async (): Promise<void> => {
    await messagesListRef.value?.scrollToBottom(smooth);
    for (let pass = 0; pass < 2; pass += 1) {
      await nextFrame();
      if (!stickToBottom.value) return;
      const el = messagesListRef.value?.getScrollContainer() ?? null;
      if (el) el.scrollTop = el.scrollHeight;
    }
  };
  void settle();
}

/** 接近顶部自动加载更早的，接近底部自动加载更新的 */
function onMessagesScroll(event?: Event): void {
  const list =
    (event?.target as HTMLElement | null) ?? messagesListRef.value?.getScrollContainer() ?? null;
  if (!list) return;

  const distance = list.scrollHeight - list.scrollTop - list.clientHeight;
  stickToBottom.value = distance < 80;
  if (stickToBottom.value) newMessageCount.value = 0;

  if (searchMode.value) return;
  if (suppressAutoLoad) return;
  if (list.scrollTop < 120 && hasMore.value && !loadingOlder.value) {
    void loadOlder();
  }
  if (distance < 120 && hasNewer.value && !newerCooldown) {
    void loadNewer();
  }
}

/** 重新拉最近一页，用于「回到最新」或窗口裁掉了较新消息之后 */
async function reloadLatest(): Promise<void> {
  const target = peer.value;
  if (!target) return;

  try {
    const loaded = await chatApi.messages(target.id, { limit: 50 });
    if (peer.value?.id !== target.id) return;

    messages.value = loaded.slice(-WINDOW_SIZE);
    hasMore.value = loaded.length >= 50;
    hasNewer.value = false;
    newMessageCount.value = 0;
    scrollToBottom();
    await chatApi.read(target.id).catch(() => undefined);
  } catch (error) {
    message.error((error as Error).message);
  }
}

function jumpToBottom(): void {
  if (hasNewer.value) {
    void reloadLatest();
    return;
  }
  scrollToBottom(true);
}

/** 从窗口顶部裁掉 count 条，并把当前视口顶部的消息钉回原位 */
async function trimTop(count: number): Promise<void> {
  if (count <= 0) return;

  const anchor = captureMessageAnchor();
  messages.value = messages.value.slice(count);
  hasMore.value = true;

  if (anchor) await restoreMessageAnchor(anchor);
}

async function appendMessage(incoming: ChatMessage): Promise<void> {
  if (messages.value.some((item) => item.id === incoming.id)) return;

  const follow = stickToBottom.value || incoming.mine;
  messages.value = [...messages.value, incoming];

  if (messages.value.length > WINDOW_SIZE) {
    await trimTop(messages.value.length - WINDOW_SIZE);
  }

  if (follow) {
    scrollToBottom(true);
  } else {
    newMessageCount.value += 1;
  }
}

/* ----------------------------- 搜索 / 日期过滤 ----------------------------- */

function toggleSearchPanel(): void {
  searchOpen.value = !searchOpen.value;
  if (!searchOpen.value && searchMode.value) {
    closeSearchResults();
  }
}

function closeSearchResults(): void {
  searchMode.value = false;
  searchResults.value = [];
  searchHasMore.value = false;
  searchCursor.value = null;
  selectionMode.value = false;
  selectedIds.value = [];
}

function onChatMore(key: string | number): void {
  if (key === 'search') {
    searchOpen.value = true;
    return;
  }
  if (key === 'select') {
    toggleSelectionMode();
    return;
  }
  if (key === 'clear') clearConversation();
}

async function nudgePeer(): Promise<void> {
  const target = peer.value;
  if (!target || target.self) return;

  try {
    const result = await chatApi.nudge(target.id);
    if (result.limited) {
      const seconds = Math.max(1, Math.ceil((result.retryAfterMs ?? 30_000) / 1000));
      message.warning(`抖一抖太频繁了，请 ${seconds} 秒后再试`);
      return;
    }
    if (result.online) message.success('已抖一抖');
    else message.warning('好友不在线');
  } catch (error) {
    message.error((error as Error).message);
  }
}

/** 单条消息的更多操作 */
function messageOptions(msg: ChatMessage): DropdownOption[] {
  const options: DropdownOption[] = [{ key: 'forward', label: '转发' }];
  if (msg.fileUrl && (msg.type === 'image' || msg.type === 'file')) {
    options.push({ key: 'download', label: '下载' });
  }
  if (msg.type === 'text') options.push({ key: 'edit', label: '编辑' });
  if (msg.mine) {
    options.push(dividerOption('divider-recall'));
    options.push(dangerOption('撤回', 'recall'));
  }
  return options;
}

function onMessageAction(msg: ChatMessage, key: string | number): void {
  if (key === 'forward') {
    selectedIds.value = [msg.id];
    selectionMode.value = false;
    openForward();
    return;
  }
  if (key === 'download') {
    downloadMessageFile(msg);
    return;
  }
  if (key === 'recall') {
    selectedIds.value = [msg.id];
    recallSelected();
    return;
  }
  if (key === 'edit') fillComposerFromMessage(msg);
}

/** 下载聊天附件（图片/文件），不走点击预览的播放逻辑 */
function downloadMessageFile(msg: ChatMessage): void {
  const url = chatFileDownloadUrl(msg);
  if (!url) {
    message.warning('附件已失效');
    return;
  }
  const link = document.createElement('a');
  link.href = url;
  link.download = msg.name || 'download';
  document.body.appendChild(link);
  link.click();
  link.remove();
}

/** 「编辑」只是把消息内容放进输入框，不会修改原消息 */
function fillComposerFromMessage(msg: ChatMessage): void {
  draft.value = msg.content;
  void nextTick(() => {
    composerInput.value?.focus();
    autoResizeInput();
  });
}

async function runSearch(): Promise<void> {
  const target = peer.value;
  if (!target) return;

  const keyword = searchQuery.value.trim();
  const from = searchFrom.value ? new Date(`${searchFrom.value}T00:00:00`).getTime() : undefined;
  const to = searchTo.value ? new Date(`${searchTo.value}T23:59:59.999`).getTime() : undefined;

  if (!keyword && from === undefined && to === undefined) {
    message.warning('请输入关键词或选择日期范围');
    return;
  }

  searchLoading.value = true;
  try {
    const results = await chatApi.messages(target.id, {
      q: keyword || undefined,
      from,
      to,
      limit: 100,
    });
    if (peer.value?.id !== target.id) return;
    // 接口按时间正序返回，搜索列表改成新的在上面，方便继续加载更早的消息
    const page = [...results].reverse();
    searchResults.value = page;
    searchHasMore.value = results.length === 100;
    searchCursor.value = page[page.length - 1]?.createdAt ?? null;
    searchMode.value = true;
    selectionMode.value = false;
    selectedIds.value = [];
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    searchLoading.value = false;
  }
}

async function loadMoreSearch(): Promise<void> {
  const target = peer.value;
  if (
    !target ||
    !searchMode.value ||
    !searchHasMore.value ||
    searchLoadingMore.value ||
    searchCursor.value == null
  ) {
    return;
  }

  const keyword = searchQuery.value.trim();
  const from = searchFrom.value ? new Date(`${searchFrom.value}T00:00:00`).getTime() : undefined;
  const to = searchTo.value ? new Date(`${searchTo.value}T23:59:59.999`).getTime() : undefined;

  searchLoadingMore.value = true;
  try {
    const results = await chatApi.messages(target.id, {
      q: keyword || undefined,
      from,
      to,
      before: searchCursor.value,
      limit: 100,
    });
    if (peer.value?.id !== target.id) return;

    const older = [...results].reverse();
    const known = new Set(searchResults.value.map((item) => item.id));
    searchResults.value = [...searchResults.value, ...older.filter((item) => !known.has(item.id))];
    searchHasMore.value = results.length === 100;
    const last = older[older.length - 1];
    if (last) searchCursor.value = last.createdAt;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    searchLoadingMore.value = false;
  }
}

/** 从搜索结果跳回会话里的那条消息，并短暂高亮 */
async function jumpToMessage(target: ChatMessage): Promise<void> {
  const current = peer.value;
  if (!current) return;

  searchMode.value = false;
  selectionMode.value = false;
  selectedIds.value = [];
  loading.value = true;
  suppressAutoLoad = true;

  try {
    // 目标前后各取 25 条，这样目标能滚到视口中间，也能看到上下文
    const [older, newer] = await Promise.all([
      chatApi.messages(current.id, { before: target.createdAt + 1, limit: 25 }),
      chatApi.messages(current.id, { after: target.createdAt, limit: 25 }),
    ]);
    if (peer.value?.id !== current.id) return;

    messages.value = [...older, ...newer].slice(-WINDOW_SIZE);
    hasMore.value = older.length >= 25;
    hasNewer.value = newer.length >= 25;
    stickToBottom.value = false;
    newMessageCount.value = 0;

    await nextTick();
    const list = messagesListRef.value;
    if (!list) return;

    list.scrollToKey(target.id);
    await nextTick();
    const container = list.getScrollContainer();
    const el = container?.querySelector<HTMLElement>(`[data-vl-key="${target.id}"]`);
    if (container && el) {
      const delta = el.getBoundingClientRect().top - container.getBoundingClientRect().top;
      container.scrollTop += delta - container.clientHeight / 2 + el.offsetHeight / 2;
      el.classList.add('flash');
      window.setTimeout(() => el.classList.remove('flash'), 1800);
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
    window.setTimeout(() => {
      suppressAutoLoad = false;
    }, 320);
  }
}

/* ------------------------------- 多选操作 ------------------------------- */

/** 一次最多选择 200 条，和后端批量撤回/转发的上限保持一致 */
const SELECT_LIMIT = 200;

function toggleSelectionMode(): void {
  selectionMode.value = !selectionMode.value;
  selectedIds.value = [];
  messageAnchor.value = null;
  if (selectionMode.value) {
    searchMode.value = false;
    searchOpen.value = false;
  }
}

function toggleMessageSelected(id: string, shiftKey = false): void {
  if (shiftKey && messageAnchor.value) {
    const pool = searchMode.value ? searchResults.value : messages.value;
    const list = pool.map((msg) => msg.id);
    const from = list.indexOf(messageAnchor.value);
    const to = list.indexOf(id);
    if (from >= 0 && to >= 0) {
      const start = Math.min(from, to);
      const end = Math.max(from, to);
      const range = list.slice(start, end + 1);
      selectedIds.value = range.slice(0, SELECT_LIMIT);
      messageAnchor.value = id;
      if (range.length > SELECT_LIMIT) {
        message.warning(`一次最多选择 ${SELECT_LIMIT} 条消息`);
      }
      return;
    }
  }

  if (selectedSet.value.has(id)) {
    selectedIds.value = selectedIds.value.filter((item) => item !== id);
    messageAnchor.value = id;
    return;
  }
  if (selectedIds.value.length >= SELECT_LIMIT) {
    message.warning(`一次最多选择 ${SELECT_LIMIT} 条消息`);
    return;
  }
  selectedIds.value = [...selectedIds.value, id];
  messageAnchor.value = id;
}

function onMessageClick(msg: ChatMessage, event: MouseEvent): void {
  const modifier = event.shiftKey || event.ctrlKey || event.metaKey;
  if (!selectionMode.value && !modifier) return;

  if (!selectionMode.value) {
    selectionMode.value = true;
    searchMode.value = false;
    searchOpen.value = false;
  }

  toggleMessageSelected(msg.id, event.shiftKey);
}

function onMessageContentClick(msg: ChatMessage, event: MouseEvent, action: () => void): void {
  const modifier = event.shiftKey || event.ctrlKey || event.metaKey;
  if (modifier || selectionMode.value) {
    event.preventDefault();
    event.stopPropagation();
    onMessageClick(msg, event);
    return;
  }
  action();
}

function openVideoMessage(msg: ChatMessage): void {
  const src = chatFileUrl(msg);
  windows.open('video', {
    title: msg.name || '视频',
    key: msg.fileUrl || msg.id,
    singleton: true,
    props: {
      src,
      downloadUrl: src,
      title: msg.name || '视频',
    },
  });
}

function onFileMessageClick(msg: ChatMessage, event: MouseEvent): void {
  if (!isPlayableVideo(msg.name)) {
    onMessageContentClick(msg, event, () => undefined);
    return;
  }
  event.preventDefault();
  onMessageContentClick(msg, event, () => openVideoMessage(msg));
}

const visibleMessagePool = computed(() =>
  searchMode.value ? searchResults.value : messages.value,
);
const allVisibleMessagesSelected = computed(() => {
  const pool = visibleMessagePool.value.slice(0, SELECT_LIMIT);
  return pool.length > 0 && pool.every((msg) => selectedSet.value.has(msg.id));
});

function selectAllVisible(): void {
  const pool = visibleMessagePool.value;
  selectedIds.value = pool.slice(0, SELECT_LIMIT).map((msg) => msg.id);
  messageAnchor.value = null;
  if (pool.length > SELECT_LIMIT) {
    message.warning(`一次最多选择 ${SELECT_LIMIT} 条，已选择前 ${SELECT_LIMIT} 条`);
  }
}

function toggleMessageSelectAll(): void {
  if (allVisibleMessagesSelected.value) {
    clearSelection();
    return;
  }
  selectAllVisible();
}

function clearSelection(): void {
  selectedIds.value = [];
  messageAnchor.value = null;
}

function recallSelected(): void {
  const target = peer.value;
  if (!target) return;

  const own = messages.value.filter((msg) => msg.mine && selectedSet.value.has(msg.id));
  if (own.length === 0) {
    message.warning('只能撤回自己发送的消息');
    return;
  }

  const skipped = selectedIds.value.length - own.length;
  dialog.warning({
    title: '撤回消息',
    content:
      skipped > 0
        ? `撤回 ${own.length} 条自己的消息，跳过 ${skipped} 条对方的消息？`
        : `撤回选中的 ${own.length} 条消息？`,
    positiveText: '撤回',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await chatApi.recall(
          target.id,
          own.map((msg) => msg.id),
        );
        const removed = new Set(result.recalled);
        messages.value = messages.value.filter((msg) => !removed.has(msg.id));
        searchResults.value = searchResults.value.filter((msg) => !removed.has(msg.id));
        selectedIds.value = [];
        selectionMode.value = false;
        message.success(`已撤回 ${result.recalled.length} 条消息`);
        // 只更新本地会话预览，不重拉联系人列表
        applyRecallPreview(target.id, removed);
        void refreshTotalUnread();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function clearConversation(): void {
  const target = peer.value;
  if (!target) return;

  dialog.warning({
    title: '清空聊天',
    content: `将删除与「${target.displayName}」的全部聊天记录，对方也会一起清空，此操作不可恢复。`,
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await chatApi.clear(target.id);
        messages.value = [];
        searchResults.value = [];
        hasMore.value = false;
        hasNewer.value = false;
        newMessageCount.value = 0;
        searchMode.value = false;
        selectionMode.value = false;
        selectedIds.value = [];
        applyClearPreview(target.id, me.value, true);
        void refreshTotalUnread();
        message.success('聊天记录已清空');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function openForward(): void {
  if (selectedIds.value.length === 0) {
    message.warning('请先选择要转发的消息');
    return;
  }
  forwardTargetId.value = '';
  forwardFilter.value = '';
  forwardQuery.value = '';
  forwardResults.value = [];
  forwardTotal.value = 0;
  forwardNextCursor.value = null;
  forwardOpen.value = true;
  void loadForwardContacts(true);
  void nextTick(() => {
    forwardSearchInput.value?.focus();
    forwardListRef.value?.scrollTo({ position: 'top' });
  });
}

async function loadForwardContacts(reset = false): Promise<void> {
  const seq = ++forwardLoadSeq;
  if (reset) {
    forwardLoading.value = true;
    forwardLoadingMore.value = false;
  } else {
    forwardLoadingMore.value = true;
  }

  try {
    const page = await chatApi.contacts({
      pageSize: FORWARD_PAGE_SIZE,
      q: forwardQuery.value,
      cursor: reset ? undefined : (forwardNextCursor.value ?? undefined),
    });
    if (seq !== forwardLoadSeq) return;

    if (reset) {
      forwardResults.value = page.items;
    } else {
      const known = new Set(forwardResults.value.map((contact) => contact.id));
      forwardResults.value = [
        ...forwardResults.value,
        ...page.items.filter((contact) => !known.has(contact.id)),
      ];
    }
    forwardTotal.value = page.total;
    forwardNextCursor.value = page.nextCursor;
  } catch (error) {
    if (seq === forwardLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === forwardLoadSeq) {
      forwardLoading.value = false;
      forwardLoadingMore.value = false;
    }
  }
}

function onForwardScroll(event: Event): void {
  const element = event.target as HTMLElement | null;
  if (!element) return;
  if (forwardLoading.value || forwardLoadingMore.value || !forwardNextCursor.value) {
    return;
  }
  const distanceToBottom = element.scrollHeight - element.scrollTop - element.clientHeight;
  if (distanceToBottom <= 120) void loadForwardContacts();
}

function applyForwardSearch(): void {
  forwardQuery.value = forwardFilter.value.trim();
  forwardTargetId.value = '';
  forwardResults.value = [];
  forwardTotal.value = 0;
  forwardNextCursor.value = null;
  forwardListRef.value?.scrollTo({ position: 'top' });
  void loadForwardContacts(true);
}

async function doForward(): Promise<void> {
  const target = peer.value;
  if (!target || !forwardTargetId.value) return;

  forwarding.value = true;
  try {
    const result = await chatApi.forward(target.id, forwardTargetId.value, selectedIds.value);
    message.success(`已转发 ${result.forwarded} 条消息`);
    forwardOpen.value = false;
    selectionMode.value = false;
    selectedIds.value = [];
    // 本地更新被转发联系人的预览，不重拉联系人列表
    const forwarded = result.messages.at(-1);
    if (forwarded) {
      const targetId = forwardTargetId.value;
      patchContact(targetId, { lastMessage: forwarded });
      if (contactsScrollTop <= 8 && !contactsLoading.value) reorderContactsSoon();
      else pendingContactReorder.value = true;
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    forwarding.value = false;
  }
}

function patchContact(id: string, patch: Partial<ChatContact>): boolean {
  let found = false;
  const index = contacts.value.findIndex((contact) => contact.id === id);
  const existing = index >= 0 ? contacts.value[index] : undefined;
  if (existing) {
    contacts.value.splice(index, 1, { ...existing, ...patch });
    found = true;
  }
  if (peer.value?.id === id) {
    peer.value = { ...peer.value, ...patch };
    found = true;
  }
  if (profileContact.value?.id === id) {
    profileContact.value = { ...profileContact.value, ...patch };
    found = true;
  }
  return found;
}

/** 撤回消息后，只有被撤回的是最后一条时才需要改会话预览 */
function applyRecallPreview(peerId: string, recalled: Set<string>): void {
  const contact =
    peer.value?.id === peerId ? peer.value : contacts.value.find((item) => item.id === peerId);
  const last = contact?.lastMessage;
  if (!last || !recalled.has(last.id)) return;
  patchContact(peerId, {
    lastMessage: threadPreviewMessage(
      'recalled',
      '消息已撤回',
      last.mine ? me.value : peerId,
      last.createdAt,
    ),
  });
}

/** 清空会话后本地更新预览；selfAction 为 true 时强制覆盖，处理推送先到的情况 */
function applyClearPreview(peerId: string, fromId: string, selfAction = false): void {
  const contact =
    peer.value?.id === peerId ? peer.value : contacts.value.find((item) => item.id === peerId);
  const last = contact?.lastMessage;
  if (!selfAction && last?.id === 'thread:cleared') return;
  patchContact(peerId, {
    lastMessage: threadPreviewMessage(
      'cleared',
      '聊天记录已清空',
      fromId,
      last?.createdAt ?? Date.now(),
    ),
  });
}

/** 新会话不在已加载范围内时按 id 补一条，而不是整表重拉 */
async function ensureContactLoaded(
  id: string,
  incoming: ChatMessage,
  unread: number,
): Promise<void> {
  try {
    const contact = await chatApi.contact(id);
    if (contacts.value.some((item) => item.id === id)) return;
    // 这个好友本来就在总数里，只是没加载到当前分页
    // 先追加到末尾不会影响正在阅读的位置；回到顶部时再本地重排
    contacts.value = [...contacts.value, { ...contact, lastMessage: incoming, unread }];
    if (contactsScrollTop <= 8) reorderContacts();
    else pendingContactReorder.value = true;
  } catch {
    // 拿不到就等下一次同步
  }
}

function touchContact(incoming: ChatMessage): void {
  const otherId = incoming.fromId === me.value ? incoming.toId : incoming.fromId;
  const contact = contacts.value.find((item) => item.id === otherId);
  const unread =
    otherId === peer.value?.id || incoming.fromId === me.value ? 0 : (contact?.unread ?? 0) + 1;

  const found = patchContact(otherId, { lastMessage: incoming, unread });

  if (!found) {
    void ensureContactLoaded(otherId, incoming, unread);
  } else if (contactsScrollTop <= 8 && !contactsLoading.value) {
    // 在顶部时直接按本地数据重排，不重新请求
    reorderContactsSoon();
  } else {
    pendingContactReorder.value = true;
  }

  if (incoming.toId === me.value) void refreshTotalUnread();
}

async function handleFriendEvent(data: {
  kind?: string;
  request?: { user: ChatUser };
  friend?: ChatUser;
  friendId?: string;
  friendIds?: string[];
  userId?: string;
  online?: boolean;
  remark?: string;
  muted?: boolean;
}): Promise<void> {
  switch (data.kind) {
    case 'presence': {
      const id = data.userId;
      const online = data.online;
      if (!id || typeof online !== 'boolean') break;
      patchContact(id, { online });
      break;
    }
    case 'friend-remark': {
      const id = data.friendId;
      if (!id) break;
      const remark = typeof data.remark === 'string' ? data.remark : '';
      contacts.value = contacts.value.map((contact) =>
        contact.id === id ? applyRemark(contact, remark) : contact,
      );
      if (peer.value?.id === id) peer.value = applyRemark(peer.value, remark);
      break;
    }
    case 'friend-muted': {
      const ids = data.friendIds?.length ? data.friendIds : data.friendId ? [data.friendId] : [];
      if (ids.length === 0) break;
      const muted = data.muted === true;
      const affected = new Set(ids);
      contacts.value = contacts.value.map((contact) =>
        affected.has(contact.id) ? { ...contact, muted } : contact,
      );
      if (peer.value && affected.has(peer.value.id)) peer.value = { ...peer.value, muted };
      break;
    }
    case 'friend-request':
      await loadRequestCount();
      break;
    case 'friend-accepted':
      // 服务端已经推送了完整好友信息，本地插入即可，不重拉分页列表
      if (data.friend) upsertContact(data.friend);
      await loadRequestCount();
      break;
    case 'friend-request-rejected':
    case 'friend-request-cancelled':
      await loadRequestCount();
      break;
    case 'friend-removed': {
      const ids = data.friendIds?.length ? data.friendIds : data.friendId ? [data.friendId] : [];
      if (ids.length === 0) break;
      const removed = new Set(ids);
      const before = contacts.value.length;
      contacts.value = contacts.value.filter((contact) => !removed.has(contact.id));
      if (selectedContactIds.value.some((id) => removed.has(id))) {
        selectedContactIds.value = selectedContactIds.value.filter((id) => !removed.has(id));
      }
      if (peer.value && removed.has(peer.value.id)) {
        peer.value = null;
        messages.value = [];
        hasMore.value = false;
      }
      // 自己删除时本地已经移除过，这里只统计远端删除带来的数量变化
      contactsTotal.value = Math.max(0, contactsTotal.value - (before - contacts.value.length));
      // 本地已经移除，重拉整表会让已加载的分页退回首屏，列表滚动位置随之上跳
      await loadRequestCount();
      void refreshTotalUnread();
      break;
    }
    default:
      break;
  }
}

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'chat') return;
    const data = event.data as {
      message?: ChatMessage;
      kind?: string;
      request?: { user: ChatUser };
      friend?: ChatUser;
      friendId?: string;
      friendIds?: string[];
      userId?: string;
      online?: boolean;
      remark?: string;
      muted?: boolean;
      peerId?: string;
      peerIds?: string[];
      user?: {
        id: string;
        username: string;
        displayName: string;
        avatar: string;
        updatedAt: number;
      };
      ids?: string[];
    };

    if (data.kind === 'user-profile' && data.user) {
      const user = data.user;
      contacts.value = contacts.value.map((contact) => {
        if (contact.id !== user.id) return contact;
        if (contact.self) return { ...contact, avatar: user.avatar };
        return {
          ...contact,
          username: user.username,
          nickname: user.displayName,
          displayName: contact.remark || user.displayName,
          avatar: user.avatar,
        };
      });
      if (peer.value?.id === user.id) {
        peer.value = {
          ...peer.value,
          username: user.username,
          nickname: user.displayName,
          displayName: peer.value.remark || user.displayName,
          avatar: user.avatar,
        };
      }
      if (profileContact.value?.id === user.id) {
        profileContact.value = {
          ...profileContact.value,
          username: user.username,
          nickname: user.displayName,
          displayName: profileContact.value.remark || user.displayName,
          avatar: user.avatar,
        };
      }
      if (auth.user?.id === user.id) {
        auth.setUser({
          ...auth.user,
          username: user.username,
          displayName: user.displayName,
          avatar: user.avatar,
          updatedAt: user.updatedAt,
        });
      }
      return;
    }

    if (data.kind === 'conversation-read') {
      const read = new Set<string>();
      if (data.peerId) read.add(data.peerId);
      for (const id of data.peerIds ?? []) read.add(id);
      contacts.value = contacts.value.map((contact) =>
        read.has(contact.id) ? { ...contact, unread: 0 } : contact,
      );
      if (peer.value && read.has(peer.value.id)) peer.value = { ...peer.value, unread: 0 };
      void refreshTotalUnread();
      return;
    }

    if (data.kind === 'all-read') {
      contacts.value = contacts.value.map((contact) =>
        contact.unread ? { ...contact, unread: 0 } : contact,
      );
      if (peer.value?.unread) peer.value = { ...peer.value, unread: 0 };
      totalUnread.value = 0;
      return;
    }

    if (data.kind === 'messages-recalled') {
      const removed = new Set(data.ids ?? []);
      messages.value = messages.value.filter((msg) => !removed.has(msg.id));
      searchResults.value = searchResults.value.filter((msg) => !removed.has(msg.id));
      selectedIds.value = selectedIds.value.filter((id) => !removed.has(id));
      if (data.peerId) applyRecallPreview(data.peerId, removed);
      void refreshTotalUnread();
      return;
    }

    if (data.kind === 'conversation-cleared') {
      if (peer.value?.id === data.peerId) {
        messages.value = [];
        hasMore.value = false;
        hasNewer.value = false;
        newMessageCount.value = 0;
        searchMode.value = false;
        searchResults.value = [];
        selectionMode.value = false;
        selectedIds.value = [];
      }
      if (data.peerId) applyClearPreview(data.peerId, data.peerId);
      void refreshTotalUnread();
      return;
    }

    if (data.kind) {
      void handleFriendEvent(data);
      return;
    }

    const incoming = data.message;
    if (!incoming) return;

    const involvesCurrent =
      peer.value !== null &&
      ((incoming.fromId === me.value && incoming.toId === peer.value.id) ||
        (incoming.toId === me.value && incoming.fromId === peer.value.id));

    touchContact(incoming);

    if (involvesCurrent) {
      void appendMessage(incoming);
      if (incoming.fromId !== me.value) {
        void chatApi.read(peer.value!.id).catch(() => undefined);
        void notifications.markRef('chat', peer.value!.id);
      }
    }
  },
);

async function sendText(): Promise<void> {
  const target = peer.value;
  const text = draft.value.trim();
  if (!target || sending.value) return;
  // 空内容点发送：清掉空白字符，把被撑高的输入框收回去
  if (!text) {
    clearComposer();
    return;
  }

  sending.value = true;
  try {
    const sent = await chatApi.send({ peerId: target.id, type: 'text', text });
    void appendMessage(sent);
    touchContact(sent);

    if (draftTimer) {
      clearTimeout(draftTimer);
      draftTimer = null;
    }
    pendingDraft = null;
    applyingDraft = true;
    draft.value = '';
    setContactDraft(target.id, '');
    emojiOpen.value = false;
    void nextTick(autoResizeInput);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    sending.value = false;
  }
}

function clearComposer(): void {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
  pendingDraft = null;
  applyingDraft = true;
  draft.value = '';
  if (peer.value) setContactDraft(peer.value.id, '');
  void nextTick(() => {
    autoResizeInput();
    composerInput.value?.focus();
  });
}

function sendAttachment(kind: 'image' | 'file' | 'voice', file: File, duration = 0): void {
  const target = peer.value;
  if (!target) return;

  uploads.enqueue({
    target: 'chat',
    file,
    meta: { kind, peerId: target.id, duration },
    onSuccess: (result) => {
      const payload = result as ChatUploadResult;
      if (payload.message) {
        if (peer.value?.id === target.id) void appendMessage(payload.message);
        touchContact(payload.message);
        return;
      }

      // 兼容没有服务端建消息的旧版本
      void chatApi
        .send({
          peerId: target.id,
          type: kind,
          key: payload.key,
          name: payload.name,
          duration,
        })
        .then((sent) => {
          if (peer.value?.id === target.id) void appendMessage(sent);
          touchContact(sent);
        })
        .catch((error: unknown) => message.error((error as Error).message));
    },
    onError: (error) => message.error(error.message),
  });
}

function onImageChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  for (const file of Array.from(input.files ?? [])) {
    void sendAttachment('image', file);
  }
  input.value = '';
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  for (const file of Array.from(input.files ?? [])) {
    void sendAttachment('file', file);
  }
  input.value = '';
}

function onPaste(event: ClipboardEvent): void {
  const items = event.clipboardData?.items;
  if (!items) return;

  for (const item of items) {
    if (item.kind !== 'file' || !item.type.startsWith('image/')) continue;
    const file = item.getAsFile();
    if (!file) continue;
    event.preventDefault();
    void sendAttachment('image', file);
    return;
  }
}

function insertEmoji(emoji: string): void {
  const input = composerInput.value;
  const start = input?.selectionStart ?? draft.value.length;
  const end = input?.selectionEnd ?? draft.value.length;

  draft.value = draft.value.slice(0, start) + emoji + draft.value.slice(end);

  void nextTick(() => {
    const element = composerInput.value;
    if (!element) return;
    const position = start + emoji.length;
    element.focus();
    element.setSelectionRange(position, position);
    autoResizeInput();
  });
}

/* ------------------------------- 语音 ------------------------------- */

async function toggleRecord(): Promise<void> {
  if (recording.value) {
    recorder?.stop();
    return;
  }

  if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === 'undefined') {
    message.warning('当前浏览器不支持录音');
    return;
  }

  try {
    const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    const preferred = MediaRecorder.isTypeSupported('audio/webm;codecs=opus')
      ? 'audio/webm;codecs=opus'
      : '';
    recorder = new MediaRecorder(stream, preferred ? { mimeType: preferred } : undefined);
    recordChunks = [];
    recordStartedAt = Date.now();
    recordSeconds.value = 0;
    recordCancelled = false;
    recording.value = true;

    recorder.ondataavailable = (event) => {
      if (event.data.size > 0) recordChunks.push(event.data);
    };

    recorder.onstop = () => {
      const duration = Math.max(1, Math.round((Date.now() - recordStartedAt) / 1000));
      const blob = new Blob(recordChunks, { type: recorder?.mimeType || 'audio/webm' });
      const cancelled = recordCancelled;
      recordCancelled = false;
      stream.getTracks().forEach((track) => track.stop());
      recording.value = false;
      if (recordTimer) clearInterval(recordTimer);
      recordTimer = null;

      if (cancelled) {
        recordChunks = [];
        return;
      }

      if (blob.size > 0) {
        const file = new File([blob], 'voice.webm', { type: blob.type });
        void sendAttachment('voice', file, duration);
      }
    };

    recordTimer = setInterval(() => {
      recordSeconds.value = Math.round((Date.now() - recordStartedAt) / 1000);
    }, 250);

    recorder.start();
  } catch {
    message.error('无法使用麦克风，请检查浏览器权限');
  }
}

function cancelRecord(): void {
  if (!recording.value) return;
  recordCancelled = true;
  recorder?.stop();
}

useEventListener(window, 'keydown', (event) => {
  if (event.key === 'Escape' && recording.value) {
    event.preventDefault();
    cancelRecord();
  }
});

function playVoice(msg: ChatMessage): void {
  if (playingVoice.value === msg.id) {
    voiceAudio?.pause();
    playingVoice.value = '';
    return;
  }

  voiceAudio?.pause();
  voiceAudio = new Audio(chatFileUrl(msg));
  playingVoice.value = msg.id;
  voiceAudio.onended = () => {
    playingVoice.value = '';
  };
  void voiceAudio.play().catch(() => {
    playingVoice.value = '';
  });
}

function openImage(msg: ChatMessage): void {
  const index = imageMessages.value.findIndex((item) => item.id === msg.id);
  imageViewerStart.value = Math.max(0, index);
  imageViewerOpen.value = true;
}

function openAvatarPreview(): void {
  const contact = profileContact.value;
  const src = avatarOriginal(contact?.avatar);
  if (!contact || !src || !showAvatar(contact.avatar)) return;
  avatarViewerImages.value = [
    {
      src,
      name: `${contact.displayName || '用户'}的头像`,
      downloadUrl: src,
    },
  ];
  avatarViewerOpen.value = true;
}

function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const rounded = value >= 10 || unit === 0 ? Math.round(value) : value.toFixed(1);
  return `${rounded} ${units[unit]}`;
}

/* ------------------------------- 展示 ------------------------------- */

function formatTime(ms: number): string {
  const date = new Date(ms);
  const today = new Date();
  const sameDay =
    date.getFullYear() === today.getFullYear() &&
    date.getMonth() === today.getMonth() &&
    date.getDate() === today.getDate();

  return sameDay
    ? date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
    : date.toLocaleString('zh-CN', {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      });
}

function showTime(index: number): boolean {
  if (index === 0) return true;
  const current = messages.value[index];
  const previous = messages.value[index - 1];
  return !current || !previous || current.createdAt - previous.createdAt > 5 * 60 * 1000;
}

function initial(name: string): string {
  return (name.trim()[0] ?? '?').toUpperCase();
}

function avatarColor(id: string): string {
  const palette = ['#22d3ee', '#6366f1', '#34d399', '#fbbf24', '#fb7185', '#a78bfa'];
  const index = [...id].reduce((sum, char) => sum + char.charCodeAt(0), 0) % palette.length;
  return palette[index] as string;
}

/** 头像地址存在且没有加载失败时才显示图片，否则回退到首字色块 */
function showAvatar(url: string | null | undefined): boolean {
  return Boolean(url) && !imageFailed(url);
}

function unreadTotal(): number {
  return totalUnread.value;
}

let hiddenAt = 0;
let disconnected = false;

function onVisibilityChange(): void {
  if (document.visibilityState === 'hidden') {
    hiddenAt = Date.now();
    return;
  }
  if (Date.now() - hiddenAt < 10_000) return;
  if (selectMode.value) return;
  // 回到页面只同步计数；消息由实时连接推送，不打乱好友列表和滚动位置
  void Promise.all([loadRequestCount(), refreshTotalUnread()]);
}

watch(
  () => realtime.status,
  (status) => {
    if (status === 'closed') {
      disconnected = true;
      return;
    }
    if (status === 'open' && disconnected) {
      disconnected = false;
      // 断线期间可能漏掉消息：增量合并第一页，保留已加载分页和滚动位置
      void Promise.all([refreshContactsInPlace(), loadRequestCount(), refreshTotalUnread()]);
    }
  },
);

onMounted(async () => {
  document.addEventListener('visibilitychange', onVisibilityChange);
  await Promise.all([loadContacts(), loadRequestCount(), refreshTotalUnread()]);
  await applyChatIntent();
  scrollToBottom();
  void nextTick(autoResizeInput);
});

onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange);
  if (recordTimer) clearInterval(recordTimer);
  if (recording.value) {
    recordCancelled = true;
    recorder?.stop();
  }
  recorder?.stream.getTracks().forEach((track) => track.stop());
  voiceAudio?.pause();
  if (draftTimer) clearTimeout(draftTimer);
  if (contactReorderTimer) clearTimeout(contactReorderTimer);
  void persistDraft();
});
</script>

<template>
  <div ref="root" class="chat-app" :class="{ compact }">
    <TopProgress :active="headerRefreshing" />
    <div v-if="contactsOpen" class="backdrop" @click="contactsOpen = false" />

    <aside class="sidebar" :class="{ open: contactsOpen }">
      <div class="side-head">
        <span v-if="unreadTotal() > 0" class="total-unread">{{ unreadTotal() }}</span>

        <span class="head-actions">
          <button
            class="head-btn"
            title="全部标记已读"
            :disabled="totalUnread === 0 || batchBusy"
            @click="markEverythingRead"
          >
            <IconCheckCheck />
          </button>
          <button
            class="head-btn"
            :class="{ active: selectMode }"
            :title="selectMode ? '退出多选' : '多选好友'"
            @click="toggleSelectMode"
          >
            <IconListChecks />
          </button>
          <button class="head-btn" title="添加朋友" @click="openFriends('add')">
            <IconUserPlus />
            <i v-if="requestCount > 0" class="request-badge">
              {{ requestCount > 99 ? '99+' : requestCount }}
            </i>
          </button>
        </span>
      </div>

      <div class="contact-search">
        <SearchInput
          v-model="contactFilter"
          placeholder="搜索朋友"
          :busy="contactsLoading"
          :maxlength="64"
          @search="applyContactSearch"
        />
      </div>

      <SelectionBar
        v-if="selectMode"
        class="contact-selection"
        :count="selectedContactIds.length"
        :count-text="`已选 ${selectedContactIds.length}/${BATCH_LIMIT} 位`"
        :show-select-all="false"
        @clear="toggleSelectMode"
      >
        <NButton
          size="tiny"
          :disabled="selectedContactIds.length === 0 || batchBusy"
          @click="toggleSelectedMuted"
        >
          {{ selectedAllMuted ? '取消勿扰' : '开启勿扰' }}
        </NButton>
        <NButton
          size="tiny"
          type="error"
          ghost
          :disabled="selectedContactIds.length === 0 || batchBusy"
          @click="removeSelectedContacts"
        >
          删除
        </NButton>
      </SelectionBar>

      <div class="contacts">
        <button v-if="pendingContactReorder" class="reorder-hint" @click="jumpToLatestContacts">
          有新消息 ↑
        </button>

        <div class="contacts-viewport">
          <ListSkeleton v-if="contactsInitialLoading" variant="list" :count="6" />
          <CatEmpty
            v-else-if="contacts.length === 0 && contactQuery"
            size="xs"
            text="没有找到朋友"
            hint="试试用户名、昵称或备注"
          />
          <CatEmpty
            v-else-if="contacts.length === 0"
            size="xs"
            text="还没有朋友"
            hint="点上方按钮添加第一个朋友"
          />

          <NVirtualList
            v-else
            ref="contactsListRef"
            :items="contacts"
            :item-size="contactItemSize"
            key-field="id"
            ignore-item-resize
            :padding-bottom="4"
            @scroll="onContactsScroll"
          >
            <template #default="{ item: contact }">
              <button
                :key="contact.id"
                class="contact"
                :class="{
                  active: peer?.id === contact.id,
                  selected: checkedContacts.has(contact.id),
                }"
                @click="onContactClick(contact, $event)"
              >
                <SelectionCheck
                  v-if="selectMode && !contact.self"
                  class="pick"
                  :checked="checkedContacts.has(contact.id)"
                  :label="`选择 ${contact.displayName}`"
                  @pick="onContactClick(contact, $event)"
                />

                <span
                  class="avatar"
                  :class="{ 'h-avatar-transparent': showAvatar(contact.avatar) }"
                  :style="
                    showAvatar(contact.avatar) ? undefined : { background: avatarColor(contact.id) }
                  "
                  :title="contact.self ? '' : '查看好友信息'"
                  @click.stop="openFriendProfile(contact)"
                >
                  <img
                    v-if="showAvatar(contact.avatar)"
                    :src="avatarThumb(contact.avatar)"
                    alt=""
                    width="32"
                    height="32"
                    loading="lazy"
                    decoding="async"
                    @error="markImageFailed(contact.avatar)"
                  />
                  <template v-else>{{
                    contact.self ? '助' : initial(contact.displayName)
                  }}</template>
                  <i
                    class="online"
                    :class="{
                      on: contact.self ? !selfStealth : contact.online,
                      stealth: contact.self && selfStealth,
                    }"
                  />
                </span>

                <span class="contact-main">
                  <span class="contact-top">
                    <span class="contact-name">
                      <template
                        v-for="(part, partIndex) in highlightParts(contact.displayName)"
                        :key="partIndex"
                      >
                        <mark v-if="part.mark">{{ part.text }}</mark>
                        <template v-else>{{ part.text }}</template>
                      </template>
                    </span>
                    <IconBellOff
                      v-if="contact.muted && !contact.self"
                      class="muted-mark"
                      title="勿扰"
                    />
                    <span v-if="contact.lastMessage" class="contact-time">
                      {{ formatTime(contact.lastMessage.createdAt) }}
                    </span>
                  </span>
                  <span class="contact-bottom">
                    <span v-if="contact.draft" class="contact-preview draft">
                      [草稿] {{ contact.draft }}
                    </span>
                    <span v-else class="contact-preview">
                      <template v-if="contact.lastMessage?.mine">您：</template
                      >{{ chatPreview(contact.lastMessage) }}
                    </span>
                    <span v-if="contact.unread > 0" class="unread">{{
                      contact.unread > 99 ? '99+' : contact.unread
                    }}</span>
                  </span>
                </span>
              </button>
            </template>
          </NVirtualList>
        </div>

        <p v-if="contactsLoadingMore" class="contacts-loading">加载中…</p>
      </div>
    </aside>

    <main class="main">
      <template v-if="peer">
        <header class="chat-head">
          <NButton
            quaternary
            size="small"
            class="tool only-compact h-icon-btn"
            title="联系人"
            aria-label="联系人"
            @click="contactsOpen = !contactsOpen"
          >
            <template #icon><IconUsers /></template>
          </NButton>
          <div class="head-main">
            <MarqueeText class="head-name" mode="hover" :speed="30" :text="peer.displayName" />
            <span class="head-status">
              {{ peer.self ? (selfStealth ? '隐身' : '在线') : peer.online ? '在线' : '离线'
              }}<template v-if="peer.muted && !peer.self"> · 勿扰</template>
            </span>
          </div>
          <NButton
            class="h-icon-btn"
            v-if="!peer.self"
            quaternary
            size="small"
            :type="peer.muted ? 'warning' : 'default'"
            :title="peer.muted ? '关闭勿扰模式' : '开启勿扰模式'"
            aria-label="切换勿扰模式"
            :loading="mutePending.isPending(peer.id)"
            :disabled="mutePending.isPending(peer.id)"
            @click="toggleMuted()"
          >
            <template #icon>
              <IconBellOff v-if="peer.muted" />
              <IconBell v-else />
            </template>
          </NButton>
          <NButton
            class="h-icon-btn"
            v-if="!peer.self"
            quaternary
            size="small"
            title="设置备注"
            aria-label="设置备注"
            @click="openRemark()"
          >
            <template #icon><IconPencil /></template>
          </NButton>
          <NButton
            class="h-icon-btn"
            v-if="!peer.self"
            quaternary
            size="small"
            type="error"
            title="删除朋友"
            aria-label="删除朋友"
            @click="removeFriend()"
          >
            <template #icon><IconUserMinus /></template>
          </NButton>
          <NDropdown trigger="click" size="small" :options="chatMoreOptions" @select="onChatMore">
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="更多操作"
              aria-label="更多操作"
            >
              <template #icon><IconMoreHorizontal /></template>
            </NButton>
          </NDropdown>
        </header>

        <div v-if="searchOpen" class="search-bar">
          <SearchInput
            v-model="searchQuery"
            class="search-field"
            placeholder="搜索消息内容…"
            :busy="searchLoading"
            @search="runSearch"
          />
          <NDatePicker
            v-model:value="searchRange"
            type="daterange"
            size="small"
            clearable
            class="search-range"
            start-placeholder="开始日期"
            end-placeholder="结束日期"
          />
          <NButton
            class="h-icon-btn"
            quaternary
            size="small"
            title="关闭搜索"
            aria-label="关闭搜索"
            @click="toggleSearchPanel"
          >
            <template #icon><IconX /></template>
          </NButton>
        </div>

        <VirtualList
          v-if="!searchMode"
          ref="messagesListRef"
          class="messages"
          :items="messageListItems"
          :item-size="messageItemSize"
          item-resizable
          key-field="id"
          :padding-bottom="4"
          @scroll="onMessagesScroll"
        >
          <template #empty>
            <ListSkeleton v-if="messagesInitialLoading" variant="text" :count="6" />
            <CatEmpty v-else text="还没有消息" hint="打个招呼吧，猫帮你把话带到" />
          </template>

          <template #default="{ item }">
            <div v-if="item.kind === 'time'" class="time-sep">
              {{ formatTime(item.createdAt) }}
            </div>

            <div
              v-else
              class="msg-row"
              :class="{
                self: item.msg.mine,
                selecting: selectionMode,
                picked: selectedSet.has(item.msg.id),
              }"
              :data-msg-id="item.msg.id"
              @click="onMessageClick(item.msg, $event)"
            >
              <SelectionCheck
                v-if="selectionMode"
                class="msg-check"
                :checked="selectedSet.has(item.msg.id)"
                :label="`选择消息 ${chatPreview(item.msg)}`"
                @pick="toggleMessageSelected(item.msg.id, $event.shiftKey)"
              />
              <span
                v-if="!item.msg.mine"
                class="msg-avatar"
                :class="{ 'h-avatar-transparent': showAvatar(peer.avatar) }"
                :style="
                  showAvatar(peer.avatar) ? undefined : { background: avatarColor(item.msg.fromId) }
                "
              >
                <img
                  v-if="showAvatar(peer.avatar)"
                  :src="avatarThumb(peer.avatar)"
                  alt=""
                  width="32"
                  height="32"
                  loading="lazy"
                  decoding="async"
                  @error="markImageFailed(peer.avatar)"
                />
                <template v-else>{{ initial(peer.displayName) }}</template>
              </span>

              <div class="msg-body">
                <div
                  class="bubble"
                  :class="{ self: item.msg.mine, media: item.msg.type !== 'text' }"
                >
                  <p v-if="item.msg.type === 'text'" class="text">
                    <template
                      v-for="(segment, segmentIndex) in linkifyText(item.msg.content)"
                      :key="segmentIndex"
                    >
                      <a
                        v-if="segment.type === 'link'"
                        :href="segment.href"
                        target="_blank"
                        rel="noopener noreferrer"
                        @click.stop
                        ><HighlightText
                          v-if="searchMode"
                          :text="segment.text"
                          :query="searchQuery"
                        /><template v-else>{{ segment.text }}</template></a
                      >
                      <HighlightText
                        v-else-if="searchMode"
                        :text="segment.text"
                        :query="searchQuery"
                      />
                      <template v-else>{{ segment.text }}</template>
                    </template>
                  </p>

                  <div v-else-if="item.msg.type === 'image'" class="image-wrap">
                    <img
                      v-image-fallback="item.msg.fileUrl"
                      class="image"
                      :src="item.msg.thumbUrl || item.msg.fileUrl"
                      alt="图片"
                      loading="lazy"
                      decoding="async"
                      @click="onMessageContentClick(item.msg, $event, () => openImage(item.msg))"
                    />
                    <span v-if="item.msg.size" class="media-size">{{
                      formatSize(item.msg.size)
                    }}</span>
                  </div>

                  <button
                    v-else-if="item.msg.type === 'voice'"
                    class="voice"
                    @click="onMessageContentClick(item.msg, $event, () => playVoice(item.msg))"
                  >
                    <IconPlay v-if="playingVoice !== item.msg.id" class="voice-icon" />
                    <IconSquare v-else class="voice-icon" />
                    <span class="bars"
                      ><i v-for="n in 12" :key="n" :style="{ height: `${30 + ((n * 37) % 70)}%` }"
                    /></span>
                    <span class="voice-duration">{{ item.msg.duration || 1 }}″</span>
                  </button>

                  <a
                    v-else
                    class="file"
                    :href="chatFileUrl(item.msg)"
                    :download="item.msg.name"
                    @click.stop="onFileMessageClick(item.msg, $event)"
                  >
                    <IconPlay v-if="isPlayableVideo(item.msg.name)" class="file-icon" />
                    <IconFile v-else class="file-icon" />
                    <span class="file-name">{{ item.msg.name || '文件' }}</span>
                    <span v-if="item.msg.size" class="file-size">{{
                      formatSize(item.msg.size)
                    }}</span>
                    <IconDownload class="file-download" />
                  </a>
                </div>
              </div>

              <span v-if="!selectionMode" class="msg-more-wrap">
                <NDropdown
                  trigger="click"
                  size="small"
                  :options="messageOptions(item.msg)"
                  @select="(key) => onMessageAction(item.msg, key)"
                >
                  <NButton
                    quaternary
                    size="tiny"
                    class="msg-more h-icon-btn"
                    title="消息操作"
                    aria-label="消息操作"
                    @click.stop
                  >
                    <template #icon><IconMoreVertical /></template>
                  </NButton>
                </NDropdown>
              </span>

              <span
                v-if="item.msg.mine && isGroupChat"
                class="msg-avatar"
                :class="{
                  'self-avatar': !showAvatar(auth.user?.avatar),
                  'h-avatar-transparent': showAvatar(auth.user?.avatar),
                }"
              >
                <img
                  v-if="showAvatar(auth.user?.avatar)"
                  :src="avatarThumb(auth.user?.avatar)"
                  alt=""
                  width="32"
                  height="32"
                  loading="lazy"
                  decoding="async"
                  @error="markImageFailed(auth.user?.avatar)"
                />
                <template v-else>我</template>
              </span>
            </div>
          </template>
        </VirtualList>

        <div v-if="searchMode" class="search-results">
          <div class="search-summary">
            <span>
              已加载 {{ searchResults.length }} 条消息{{
                searchHasMore ? '，可继续加载更早的' : ''
              }}
            </span>
            <NButton text size="tiny" @click="closeSearchResults">返回聊天</NButton>
          </div>
          <CatEmpty
            v-if="searchResults.length === 0"
            size="xs"
            text="没有匹配的消息"
            hint="换个关键词，猫再翻翻聊天记录"
          />
          <button
            v-for="msg in searchResults"
            :key="msg.id"
            class="search-item"
            @click="jumpToMessage(msg)"
          >
            <span class="search-meta">
              {{ msg.mine ? '我' : peer.displayName }} · {{ formatTime(msg.createdAt) }}
            </span>
            <span class="search-text">
              <HighlightText :text="chatPreview(msg)" :query="searchQuery" />
            </span>
          </button>

          <button
            v-if="searchHasMore"
            class="search-more"
            :disabled="searchLoadingMore"
            @click="loadMoreSearch"
          >
            {{ searchLoadingMore ? '加载中…' : '加载更多' }}
          </button>
        </div>

        <NButton
          v-if="!searchMode && !stickToBottom"
          class="new-message-jump"
          :class="{ 'h-icon-btn': newMessageCount === 0 }"
          size="small"
          type="primary"
          :title="newMessageCount === 0 ? '回到底部' : undefined"
          @click="jumpToBottom"
        >
          <span v-if="newMessageCount > 0">
            {{ newMessageCount > 99 ? '99+' : newMessageCount }} 条新消息
          </span>
          <IconArrowDown v-else />
        </NButton>

        <SelectionBar
          v-if="selectionMode"
          class="message-selection"
          :count="selectedIds.length"
          :count-text="`已选 ${selectedIds.length} / ${SELECT_LIMIT} 条`"
          :all-selected="allVisibleMessagesSelected"
          @toggle-all="toggleMessageSelectAll"
          @clear="toggleSelectionMode"
        >
          <NButton
            size="tiny"
            type="error"
            ghost
            :disabled="ownSelectedCount === 0"
            @click="recallSelected"
          >
            撤回
          </NButton>
          <NButton size="tiny" :disabled="selectedIds.length === 0" @click="openForward">
            转发
          </NButton>
        </SelectionBar>

        <footer v-if="!selectionMode" class="composer">
          <div class="composer-tools">
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="表情"
              aria-label="表情"
              @click="emojiOpen = !emojiOpen"
            >
              <template #icon><IconSmile /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="图片"
              aria-label="图片"
              @click="imageInput?.click()"
            >
              <template #icon><IconImage /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="文件"
              aria-label="文件"
              @click="fileInput?.click()"
            >
              <template #icon><IconPaperclip /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              :type="recording ? 'error' : 'default'"
              :title="recording ? '停止并发送' : '语音'"
              aria-label="语音"
              @click="toggleRecord"
            >
              <template #icon><IconMic /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="抖一抖"
              aria-label="抖一抖"
              :disabled="!peer || peer.self"
              @click="nudgePeer"
            >
              <template #icon><IconVibrate /></template>
            </NButton>
            <span v-if="recording" class="recording-tip">
              <i class="recording-dot" />
              录音中 {{ recordSeconds }}″，点麦克风发送
              <NButton text size="tiny" title="取消发送" @click="cancelRecord">
                <template #icon><IconX /></template>
                取消
              </NButton>
            </span>
          </div>

          <div v-if="emojiOpen" class="emoji-panel">
            <button
              v-for="emoji in EMOJIS"
              :key="emoji"
              @mousedown.prevent
              @click="insertEmoji(emoji)"
            >
              {{ emoji }}
            </button>
          </div>

          <div class="input-row">
            <textarea
              ref="composerInput"
              v-model="draft"
              rows="2"
              placeholder="输入消息，Enter 发送，Shift+Enter 换行，可粘贴图片"
              @keydown.enter.exact.prevent="sendText"
              @paste="onPaste"
              @blur="flushDraft()"
            />
            <NButton
              v-if="draft"
              quaternary
              size="tiny"
              class="composer-clear h-icon-btn"
              title="清空输入"
              aria-label="清空输入"
              @click="clearComposer"
            >
              <template #icon><IconX /></template>
            </NButton>
            <NButton
              class="send-btn h-icon-btn"
              type="primary"
              size="medium"
              :disabled="!draft.trim() || sending"
              :loading="sending"
              title="发送"
              aria-label="发送"
              @click="sendText"
            >
              <template #icon><IconSend /></template>
            </NButton>
          </div>
        </footer>
      </template>

      <div v-else class="empty">
        <CatEmpty size="sm" text="还没有可以聊天的人" hint="先加几个朋友，猫帮你把话带到">
          <button class="empty-action" @click="openFriends('add')">
            <IconUserPlus />
            添加朋友
          </button>
        </CatEmpty>
      </div>
    </main>

    <FriendsDialog v-model:open="friendsOpen" :tab="friendsTab" @changed="onFriendsChanged" />
    <RemarkDialog v-model:open="remarkOpen" :contact="remarkTarget" @saved="saveRemark" />

    <FormDialog v-model:show="profileOpen" title="好友信息" width="sm" mask-closable close-on-esc>
      <template v-if="profileContact">
        <div class="friend-profile">
          <span
            class="profile-avatar"
            :class="{
              clickable: showAvatar(profileContact.avatar),
              'h-avatar-transparent': showAvatar(profileContact.avatar),
            }"
            :style="
              showAvatar(profileContact.avatar)
                ? undefined
                : { background: avatarColor(profileContact.id) }
            "
            :title="showAvatar(profileContact.avatar) ? '查看头像原图' : ''"
            @click="openAvatarPreview"
          >
            <img
              v-if="showAvatar(profileContact.avatar)"
              :src="avatarThumb(profileContact.avatar)"
              alt=""
              width="144"
              height="144"
              loading="lazy"
              decoding="async"
              @error="markImageFailed(profileContact.avatar)"
            />
            <template v-else>{{ initial(profileContact.displayName) }}</template>
          </span>
          <p class="profile-name">{{ profileContact.displayName }}</p>
          <p class="profile-username">@{{ profileContact.username }}</p>
          <p class="profile-meta">
            {{ profileContact.online ? '在线' : '离线' }} ·
            {{ profileContact.muted ? '勿扰' : '正常' }}
          </p>
          <p v-if="profileContact.remark" class="profile-meta">备注：{{ profileContact.remark }}</p>
        </div>

        <div class="profile-actions">
          <NButton size="small" @click="chatFromProfile">发消息</NButton>
          <NButton size="small" @click="remarkFromProfile">设置备注</NButton>
          <NButton
            size="small"
            :loading="mutePending.isPending(profileContact.id)"
            :disabled="mutePending.isPending(profileContact.id)"
            @click="toggleMuted(profileContact)"
          >
            {{ profileContact.muted ? '关闭勿扰' : '开启勿扰' }}
          </NButton>
          <NButton size="small" type="error" ghost @click="removeFromProfile">删除好友</NButton>
        </div>
      </template>
    </FormDialog>

    <FormDialog v-model:show="forwardOpen" title="转发消息" width="sm" mask-closable close-on-esc>
      <p class="forward-tip">选择要转发给谁，已选 {{ selectedIds.length }} 条消息</p>
      <div class="forward-search">
        <SearchInput
          ref="forwardSearchInput"
          v-model="forwardFilter"
          placeholder="搜索联系人"
          @search="applyForwardSearch"
        />
      </div>
      <div class="forward-body">
        <p v-if="forwardLoading && forwardResults.length === 0" class="forward-more">加载中…</p>
        <CatEmpty
          v-else-if="forwardResults.length === 0"
          size="xs"
          text="没有匹配的联系人"
          hint="换个名字，或者先添加好友"
        />
        <NVirtualList
          v-else
          ref="forwardListRef"
          :style="{ '--forward-row-height': `${forwardItemSize}px` }"
          :items="forwardResults"
          :item-size="forwardItemSize"
          key-field="id"
          ignore-item-resize
          :padding-bottom="4"
          @scroll="onForwardScroll"
        >
          <template #default="{ item: contact }">
            <button
              :key="contact.id"
              class="forward-row"
              :class="{ active: forwardTargetId === contact.id }"
              @click="forwardTargetId = contact.id"
            >
              <span
                class="forward-avatar"
                :class="{ 'h-avatar-transparent': showAvatar(contact.avatar) }"
                :style="
                  showAvatar(contact.avatar) ? undefined : { background: avatarColor(contact.id) }
                "
              >
                <img
                  v-if="showAvatar(contact.avatar)"
                  :src="avatarThumb(contact.avatar)"
                  alt=""
                  loading="lazy"
                  decoding="async"
                  @error="markImageFailed(contact.avatar)"
                />
                <template v-else>{{ contact.self ? '助' : initial(contact.displayName) }}</template>
              </span>
              <span class="forward-name">
                <HighlightText :text="contact.displayName" :query="forwardQuery" />
              </span>
            </button>
          </template>
        </NVirtualList>
      </div>
      <p v-if="forwardLoadingMore" class="forward-more">加载中…</p>
      <template #footer>
        <div class="forward-actions">
          <NButton size="small" @click="forwardOpen = false">取消</NButton>
          <NButton
            size="small"
            type="primary"
            :disabled="!forwardTargetId || forwarding"
            :loading="forwarding"
            @click="doForward"
          >
            <template #icon><IconForward /></template>
            转发
          </NButton>
        </div>
      </template>
    </FormDialog>

    <input ref="imageInput" type="file" accept="image/*" multiple hidden @change="onImageChange" />
    <input ref="fileInput" type="file" multiple hidden @change="onFileChange" />

    <ImageViewer
      v-if="imageViewerOpen"
      :images="imageViewerImages"
      :start="imageViewerStart"
      @close="imageViewerOpen = false"
    />

    <Teleport to="body">
      <ImageViewer
        v-if="avatarViewerOpen"
        :images="avatarViewerImages"
        :start="0"
        :style="{ zIndex: 10000 }"
        @close="avatarViewerOpen = false"
      />
    </Teleport>
  </div>
</template>

<style scoped>
.chat-app {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  background: var(--h-surface);
}

.sidebar {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  width: 17rem;
  min-height: 0;
  background: var(--h-surface);
  border-right: 1px solid var(--h-border);
}

.side-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  justify-content: flex-end;
  height: 2.75rem;
  padding: 0 0.75rem;
}

.total-unread {
  margin-left: 0;
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: #fff;
  background: #f04438;
  border-radius: 999rem;
}

.head-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
}

.head-btn {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.625rem;
  height: 1.625rem;
  font-size: 0.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.head-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.request-badge {
  position: absolute;
  top: -0.1875rem;
  right: -0.25rem;
  min-width: 0.875rem;
  padding: 0 0.1875rem;
  font-size: 0.5rem;
  font-style: normal;
  line-height: 0.875rem;
  color: #fff;
  text-align: center;
  background: #f04438;
  border-radius: 999rem;
}

.contact-search {
  flex-shrink: 0;
  margin: 0 0.625rem 0.375rem;
}

.contact-selection {
  flex-shrink: 0;
  margin: 0 0.625rem 0.5rem;
}

.contacts {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  padding: 0 0.375rem 0.5rem;
  overflow: hidden;
}

.contacts-viewport {
  flex: 1;
  min-height: 0;
}

.contacts-loading {
  flex-shrink: 0;
  padding: 0.25rem 0 0;
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: center;
}

.reorder-hint {
  flex-shrink: 0;
  width: 100%;
  padding: 0.375rem;
  margin-bottom: 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-primary);
  cursor: pointer;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.5rem;
}

.contact {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  width: 100%;
  height: 3.25rem;
  padding: 0.5rem;
  box-sizing: border-box;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.5rem;
}

.contact:hover {
  background: var(--h-hover);
}

.contact.active {
  background: var(--h-primary-soft);
}

.contact .avatar {
  cursor: pointer;
}

.contact.selected {
  background: var(--h-primary-soft);
}

.pick {
  flex-shrink: 0;
}

.avatar {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  overflow: visible;
  font-size: 0.8125rem;
  font-weight: 600;
  color: #fff;
  border-radius: 0.625rem;
}

.avatar img,
.msg-avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: center;
}

.avatar img {
  border-radius: inherit;
}

.online {
  position: absolute;
  right: -0.25rem;
  bottom: -0.25rem;
  z-index: 2;
  width: 0.625rem;
  height: 0.625rem;
  background: #94a3b8;
  border: 2px solid var(--h-surface);
  border-radius: 50%;
}

.online.on {
  background: #22c55e;
  box-shadow: 0 0 0 0.125rem color-mix(in oklab, #22c55e 24%, transparent);
}

.online.stealth {
  background: #f59e0b;
  box-shadow: 0 0 0 0.125rem color-mix(in oklab, #f59e0b 24%, transparent);
}

.contact-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.contact-top,
.contact-bottom {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
}

.contact-name {
  flex: 1;
  overflow: hidden;
  font-size: 0.8125rem;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.contact-name mark {
  padding: 0 0.1em;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.2em;
}

.contact-time {
  flex-shrink: 0;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.muted-mark {
  flex-shrink: 0;
  width: 0.8125rem;
  height: 0.8125rem;
  color: var(--h-warning);
}

.contact-preview {
  flex: 1;
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.contact-preview.draft {
  color: var(--h-warning);
}

.unread {
  flex-shrink: 0;
  min-width: 1rem;
  padding: 0 0.25rem;
  font-size: 0.5625rem;
  line-height: 1rem;
  color: #fff;
  text-align: center;
  background: #f04438;
  border-radius: 999rem;
}

.side-empty {
  padding: 1rem 0.75rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.main {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

.chat-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  height: 2.75rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.head-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.head-name {
  max-width: 100%;
  overflow: hidden;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.head-status {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.search-bar {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  padding: 0.375rem 0.75rem;
  background: var(--h-surface-2);
  border-bottom: 1px solid var(--h-border);
}

.search-field {
  flex: 1 1 10rem;
  min-width: 10rem;
}

.search-range {
  flex: 0 0 13rem;
  width: 13rem;
  min-width: 0;
}

.search-range :deep(.n-input) {
  width: 100%;
}

.tool {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tool:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tool:disabled {
  cursor: default;
  opacity: 0.4;
}

.tool:disabled:hover {
  color: inherit;
  background: transparent;
}

.tool.recording {
  color: #f04438;
  background: color-mix(in oklab, #f04438 14%, transparent);
}

.tool.muted {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 12%, transparent);
}

.tool.danger:hover {
  color: #f04438;
  background: color-mix(in oklab, #f04438 14%, transparent);
}

.messages {
  flex: 1;
  min-height: 0;
  padding: 0.75rem 1rem;
  overflow-y: auto;
  background:
    radial-gradient(circle at 20% 0%, var(--h-primary-soft), transparent 45%), var(--h-surface);
}

.new-message-jump {
  position: absolute;
  bottom: 6.25rem;
  left: 50%;
  z-index: 5;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 999rem;
  box-shadow:
    0 0.125rem 0.375rem rgba(0, 0, 0, 0.24),
    0 0.5rem 1.25rem rgba(0, 0, 0, 0.28);
  transform: translateX(-50%);
}

.new-message-jump.icon-only {
  width: 2rem;
  height: 2rem;
  padding: 0;
}

.new-message-jump svg {
  font-size: 0.875rem;
}

.search-results {
  flex: 1;
  min-height: 0;
  padding: 0.75rem 1rem;
  overflow-y: auto;
  background: var(--h-surface);
}

.search-summary {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.search-summary button {
  padding: 0.1875rem 0.5rem;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.3125rem;
}

.search-more {
  display: block;
  width: 100%;
  padding: 0.5rem;
  margin-top: 0.5rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.search-more:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.search-more:disabled {
  cursor: default;
  opacity: 0.6;
}

.search-item {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  width: 100%;
  padding: 0.4375rem 0.5rem;
  margin-bottom: 0.25rem;
  font-family: inherit;
  text-align: left;
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.search-item:hover {
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.search-meta {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.search-text {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.message-selection {
  flex-shrink: 0;
  margin: 0 0.75rem 0.5rem;
}

.forward-tip {
  margin: 0 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.forward-search {
  margin-bottom: 0.5rem;
}

.forward-body {
  display: flex;
  flex-direction: column;
  height: 16rem;
}

.forward-body :deep(.cat-empty) {
  flex: 1;
}

.forward-more {
  padding: 0.375rem 0;
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: center;
}

.forward-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  width: 100%;
  height: var(--forward-row-height, 2.625rem);
  padding: 0.375rem 0.5rem;
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

.forward-row:hover {
  background: var(--h-hover);
}

.forward-row.active {
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.forward-avatar {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  overflow: hidden;
  font-size: 0.75rem;
  color: #fff;
  border-radius: 50%;
}

.forward-avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.forward-name {
  font-size: 0.75rem;
  color: var(--h-text);
}

.forward-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

.time-sep {
  margin: 0.75rem 0 0.5rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-align: center;
}

.msg-row {
  display: flex;
  gap: 0.4375rem;
  align-items: flex-start;
  margin-bottom: 0.625rem;
}

.msg-row.selecting {
  cursor: pointer;
}

.msg-row.flash .bubble {
  animation: chat-flash 1.8s ease;
}

@keyframes chat-flash {
  0% {
    box-shadow: 0 0 0 0 var(--h-primary);
  }
  15%,
  55% {
    box-shadow: 0 0 0 2px var(--h-primary);
  }
  100% {
    box-shadow: 0 0 0 0 transparent;
  }
}

.msg-row.picked {
  background: var(--h-primary-soft);
  border-radius: 0.5rem;
  outline: 1px solid var(--h-primary-border);
}

.msg-check {
  flex-shrink: 0;
  margin-top: 0.5rem;
}

.msg-row.self {
  flex-direction: row;
  justify-content: flex-end;
}

.msg-avatar {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  overflow: hidden;
  font-size: 0.6875rem;
  font-weight: 600;
  color: #fff;
  border-radius: 0.5rem;
}

.self-avatar {
  background: var(--h-primary);
  color: var(--h-on-primary);
}

.msg-body {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  max-width: min(70%, 34rem);
}

.msg-row.self .msg-body {
  align-items: flex-end;
}

.msg-more-wrap {
  display: flex;
  flex-shrink: 0;
  align-items: flex-start;
}

.msg-row.self .msg-more-wrap {
  order: -1;
}

.msg-more {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  margin-top: 0.125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
  opacity: 0;
  transition: opacity 0.15s ease;
}

.msg-row:hover .msg-more,
.msg-row:focus-within .msg-more {
  opacity: 1;
}

.msg-more:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.msg-more svg {
  font-size: 0.875rem;
}

/* 触屏设备没有 hover，消息操作按钮常驻 */
@media (hover: none), (pointer: coarse), (max-width: 767px) {
  .msg-more {
    opacity: 1;
  }
}

.bubble {
  position: relative;
  padding: 0.4375rem 0.625rem;
  font-size: 0.8125rem;
  line-height: 1.55;
  color: var(--h-text);
  word-break: break-word;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 1rem 1rem 1rem 0.25rem;
}

.bubble.self {
  color: var(--h-text-strong);
  background: color-mix(in oklab, var(--h-primary) 20%, var(--h-surface));
  border-color: color-mix(in oklab, var(--h-primary) 26%, var(--h-border));
  box-shadow: 0 1px 2px rgb(0 0 0 / 8%);
  border-radius: 1rem 1rem 0.25rem 1rem;
}

.bubble.media {
  padding: 0.25rem;
  background: var(--h-surface-2);
}

.bubble.self.media {
  background: color-mix(in oklab, var(--h-primary) 14%, var(--h-surface-2));
}

.bubble.media .image-wrap,
.bubble.media .image {
  border-radius: 0.75rem 0.75rem 0.75rem 0.125rem;
}

.bubble.self.media .image-wrap,
.bubble.self.media .image {
  border-radius: 0.75rem 0.75rem 0.125rem 0.75rem;
}

.bubble .text {
  margin: 0;
  white-space: pre-wrap;
}

.bubble .text a {
  color: inherit;
  text-decoration: underline;
  text-underline-offset: 0.125rem;
  word-break: break-all;
}

.image {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: center;
  cursor: pointer;
  border-radius: 0.4375rem;
}

.image-wrap {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: min(13rem, 60vw);
  aspect-ratio: 4 / 3;
  overflow: hidden;
  background: var(--h-surface-2);
  border-radius: 0.4375rem;
}

.media-size {
  position: absolute;
  right: 0.375rem;
  bottom: 0.375rem;
  padding: 0.125rem 0.375rem;
  font-size: 0.5625rem;
  line-height: 1.2;
  color: #fff;
  pointer-events: none;
  background: rgba(0, 0, 0, 0.55);
  border-radius: 999px;
}

.file-size {
  flex-shrink: 0;
  font-size: 0.625rem;
  opacity: 0.7;
}

.voice {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 7rem;
  height: 1.75rem;
  padding: 0 0.25rem;
  color: inherit;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.voice-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
}

.bars {
  display: flex;
  flex: 1;
  gap: 0.0625rem;
  align-items: center;
  height: 1rem;
}

.bars i {
  flex: 1;
  background: currentcolor;
  border-radius: 999rem;
  opacity: 0.55;
}

.voice-duration {
  flex-shrink: 0;
  font-size: 0.625rem;
  opacity: 0.8;
}

.file {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 10rem;
  max-width: 16rem;
  color: inherit;
  text-decoration: none;
}

.file-icon {
  flex-shrink: 0;
  font-size: 1.25rem;
  opacity: 0.8;
}

.file-name {
  flex: 1;
  overflow: hidden;
  font-size: 0.75rem;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.file-download {
  flex-shrink: 0;
  font-size: 0.75rem;
  opacity: 0.7;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.composer {
  position: relative;
  flex-shrink: 0;
  padding: 0.375rem 0.75rem 0.625rem;
  border-top: 1px solid var(--h-border);
}

.composer-tools {
  display: flex;
  gap: 0.125rem;
  align-items: center;
  height: 1.75rem;
}

.recording-tip {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  margin-left: 0.375rem;
  font-size: 0.625rem;
  color: #f04438;
}

.recording-dot {
  width: 0.375rem;
  height: 0.375rem;
  background: #f04438;
  border-radius: 50%;
}

.recording-cancel {
  display: inline-flex;
  gap: 0.1875rem;
  align-items: center;
  padding: 0.125rem 0.375rem;
  font-size: 0.625rem;
  color: #f04438;
  cursor: pointer;
  background: color-mix(in oklab, #f04438 10%, transparent);
  border: 1px solid color-mix(in oklab, #f04438 30%, transparent);
  border-radius: 999rem;
}

.recording-cancel:hover {
  background: color-mix(in oklab, #f04438 18%, transparent);
}

.emoji-panel {
  position: absolute;
  bottom: calc(100% - 0.25rem);
  left: 0.75rem;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(1.625rem, 1fr));
  grid-auto-rows: 1.625rem;
  gap: 0.125rem;
  width: min(17.5rem, calc(100vw - 1.5rem));
  max-height: 13rem;
  padding: 0.375rem;
  overflow-x: hidden;
  overflow-y: auto;
  overscroll-behavior: contain;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: var(--h-shadow);
}

.emoji-panel button {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.625rem;
  height: 1.625rem;
  font-size: 1rem;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.emoji-panel button:hover {
  background: var(--h-hover);
}

.input-row {
  display: flex;
  gap: 0.5rem;
  align-items: flex-end;
}

textarea {
  flex: 1;
  min-width: 0;
  min-height: 2.5rem;
  max-height: 8rem;
  padding: 0.4375rem 0.625rem;
  font-family: inherit;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: var(--h-text);
  resize: none;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
}

textarea:focus {
  border-color: var(--h-primary-border);
}

.send-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.375rem;
  height: 2.375rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
}

.send-btn.idle {
  cursor: default;
  opacity: 0.4;
}

.composer-clear {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.375rem;
  height: 2.375rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.composer-clear:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.composer-clear svg {
  font-size: 0.875rem;
}

.send-btn:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.friend-profile {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 0.5rem 0 1rem;
  text-align: center;
}

.profile-avatar {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 4.5rem;
  height: 4.5rem;
  overflow: hidden;
  font-size: 1.5rem;
  font-weight: 600;
  color: #fff;
  border-radius: 1rem;
}

.profile-avatar.clickable {
  cursor: zoom-in;
}

.profile-avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.profile-name {
  margin: 0.75rem 0 0.125rem;
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-text);
}

.profile-username,
.profile-meta {
  margin: 0.125rem 0 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.profile-actions {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 0.375rem;
}

.empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  color: var(--h-text-dim);
}

.empty-icon {
  font-size: 2.5rem;
  color: var(--h-primary);
  opacity: 0.7;
}

.empty p {
  margin: 0;
  font-size: 0.75rem;
}

.empty-action {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  height: 2rem;
  margin-top: 0.25rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
}

.only-compact {
  display: none;
}

.chat-app.compact .only-compact {
  display: flex;
}

.chat-app.compact .sidebar {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  z-index: 20;
  width: min(84%, 18rem);
  transform: translateX(-100%);
  transition: transform 0.2s ease;
}

.chat-app.compact .sidebar.open {
  transform: none;
}

.chat-app.compact .backdrop {
  position: absolute;
  inset: 0;
  z-index: 15;
  background: rgba(0, 0, 0, 0.45);
}

.chat-app.compact .msg-body {
  max-width: 82%;
}

.chat-app.compact .emoji-panel {
  right: 0.75rem;
  width: auto;
}
</style>
