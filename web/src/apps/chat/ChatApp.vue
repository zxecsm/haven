<script setup lang="ts">
import { useElementSize, useEventListener } from '@vueuse/core';
import IconCheckCheck from '~icons/lucide/check-check';
import IconDownload from '~icons/lucide/download';
import IconArrowDown from '~icons/lucide/arrow-down';
import IconBell from '~icons/lucide/bell';
import IconBellOff from '~icons/lucide/bell-off';
import IconCamera from '~icons/lucide/camera';
import IconFile from '~icons/lucide/file';
import IconInfo from '~icons/lucide/info';
import IconLogOut from '~icons/lucide/log-out';
import IconPlus from '~icons/lucide/plus';
import IconForward from '~icons/lucide/forward';
import IconImage from '~icons/lucide/image';
import IconListChecks from '~icons/lucide/list-checks';
import IconMic from '~icons/lucide/mic';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconMoreVertical from '~icons/lucide/more-vertical';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPaperclip from '~icons/lucide/paperclip';
import IconPin from '~icons/lucide/pin';
import IconPlay from '~icons/lucide/play';
import IconSearch from '~icons/lucide/search';
import IconSend from '~icons/lucide/send';
import IconSmile from '~icons/lucide/smile';
import IconSquare from '~icons/lucide/square';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUserPlus from '~icons/lucide/user-plus';
import IconUsers from '~icons/lucide/users';
import IconVibrate from '~icons/lucide/vibrate';
import IconX from '~icons/lucide/x';
import {
  NButton,
  NDatePicker,
  NDropdown,
  NInput,
  NVirtualList,
  useMessage,
  type DropdownOption,
  type VirtualListInst,
} from 'naive-ui';
import { usePendingSet } from '@/composables/usePendingSet';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue';

import {
  chatApi,
  chatFileDownloadUrl,
  chatFileUrl,
  chatPreview,
  type ChatUploadResult,
} from '@/api/chat';
import BackToTop from '@/components/BackToTop.vue';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import HighlightText from '@/components/HighlightText.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import { useAuthStore } from '@/stores/auth';
import { useWindowStore } from '@/stores/window';
import { useChatIntentStore } from '@/stores/chatIntent';
import { useChatViewingStore } from '@/stores/chatViewing';
import { useNotificationStore } from '@/stores/notifications';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import type {
  ChatConversation,
  ChatConversation as ChatContact,
  ChatMember,
  ChatMessage,
  ChatReplyTo,
  ChatUser,
  ChatUserProfile,
  GroupDetail,
  GroupMemberCandidate,
} from '@/types/api';
import { useUploadStore } from '@/uploads/queue';
import { avatarOriginal, avatarThumb } from '@/utils/avatar';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { isPlayableVideo } from '@/utils/media';
import { BASE_FONT_SIZE } from '@/utils/rem';
import FriendsDialog from './FriendsDialog.vue';
import RemarkDialog from './RemarkDialog.vue';

const ULID_ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

/** 生成与服务端兼容的 26 位 ULID，用于文本消息发送幂等 */
function generateUlid(): string {
  let time = Date.now();
  const timeChars: string[] = [];
  for (let i = 0; i < 10; i += 1) {
    timeChars.push(ULID_ALPHABET[time % 32] as string);
    time = Math.floor(time / 32);
  }
  timeChars.reverse();

  const bytes = new Uint8Array(10);
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes);
  else {
    for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256);
  }
  let randomChars = '';
  let acc = 0;
  let accBits = 0;
  for (const byte of bytes) {
    acc = (acc << 8) | byte;
    accBits += 8;
    while (accBits >= 5) {
      accBits -= 5;
      randomChars += ULID_ALPHABET[(acc >>> accBits) & 31] as string;
      acc &= (1 << accBits) - 1;
    }
  }
  return timeChars.join('') + randomChars;
}

/** 返回严格大于给定 ULID 的最小同长度 ULID，用于构造包含目标消息的上界 */
function ulidSuccessor(id: string): string | null {
  if (!/^[0-9A-HJKMNP-TV-Z]{26}$/.test(id)) return null;
  const chars = [...id];
  for (let i = chars.length - 1; i >= 0; i -= 1) {
    const index = ULID_ALPHABET.indexOf(chars[i] as string);
    if (index < 0) return null;
    if (index < ULID_ALPHABET.length - 1) {
      chars[i] = ULID_ALPHABET[index + 1] as string;
      return chars.join('');
    }
    chars[i] = ULID_ALPHABET[0] as string;
  }
  return null;
}

function isMessageAfterWatermark(
  msg: Pick<ChatMessage, 'createdAt' | 'id'>,
  clearedAt: number,
  clearedId: string,
): boolean {
  return (
    msg.createdAt > clearedAt || (msg.createdAt === clearedAt && msg.id > clearedId)
  );
}

const message = useMessage();
const dialog = useSafeDialog();
const auth = useAuthStore();
const chatIntent = useChatIntentStore();
const chatViewing = useChatViewingStore();
const notifications = useNotificationStore();
const realtime = useRealtimeStore();
const settings = useSettingsStore();
const uploads = useUploadStore();
const windows = useWindowStore();

const me = computed(() => auth.user?.id ?? '');
const selfStealth = computed(() => auth.user?.stealth ?? false);

const contacts = ref<ChatContact[]>([]);
const contactsLoading = ref(false);
const contactsLoadingMore = ref(false);
const contactFilter = ref('');
const contactQuery = ref('');
const contactsNextCursor = ref<string | null>(null);
const contactsTotal = ref(0);
const contactsListRef = ref<VirtualListInst | null>(null);
const contactsListContainer = useVirtualScrollContainer(contactsListRef);
let contactsScrollTop = 0;
const pendingContactReorder = ref(false);
/** 虚拟列表 item-size 单位是 px，按当前界面缩放把 rem 行高换算成 px */
const contactItemSize = computed(() => 3.25 * BASE_FONT_SIZE * settings.scale);
/** 列表上下 / 底部留白移入滚动内容内部，滚动条贴容器边缘 */
const contactsBottomInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
const messagesInsetY = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const pickerInsetY = computed(() => Math.round(0.25 * BASE_FONT_SIZE * settings.scale));
const totalUnread = ref(0);

const CONTACTS_PAGE_SIZE = 200;
let contactLoadSeq = 0;
let contactReorderTimer: ReturnType<typeof setTimeout> | null = null;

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
const selectedAllPinned = computed(
  () =>
    selectedContacts.value.length > 0 && selectedContacts.value.every((contact) => contact.pinned),
);
const peer = ref<ChatContact | null>(null);
const isGroupChat = computed(() => peer.value?.type === 'group');
const isDirectChat = computed(() => peer.value?.type === 'direct');
const isSelfChat = computed(() => Boolean(peer.value?.self));

/** 聊天窗口是否处于最前且未最小化（被其他窗口遮挡不算正在查看） */
const chatWindowActive = computed(() => {
  const win = windows.windows.find((item) => item.app === 'chat');
  return Boolean(win && !win.minimized && windows.topId === win.id);
});

/** 真正在看当前会话：窗口在最前、页面可见且有焦点 */
function isActivelyViewing(conversationId = peer.value?.id ?? ''): boolean {
  return Boolean(
    conversationId &&
    peer.value?.id === conversationId &&
    chatWindowActive.value &&
    document.visibilityState === 'visible' &&
    document.hasFocus(),
  );
}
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
/** 正在切换置顶状态的会话 id */
const pinPending = usePendingSet<string>();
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
const jumpButtonLabel = computed(() =>
  newMessageCount.value > 0
    ? `${formatUnreadCount(newMessageCount.value)} 条新消息，回到底部`
    : '回到底部',
);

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
 * 单行消息含间距约 2.85rem，日期分隔符约 2rem，取 2.5rem 贴近常见行高又留出余量。
 */
const messageItemSize = computed(() => Math.round(2.5 * BASE_FONT_SIZE * settings.scale));

interface MessageListItem {
  id: string;
  kind: 'time' | 'message';
  createdAt: number;
  msg: ChatMessage;
  /** 群聊中是否需要渲染发送者头像；同人连续消息仅首条显示 */
  showSenderAvatar: boolean;
}

/** 把日期分隔符和消息拍平成虚拟列表条目 */
const messageListItems = computed<MessageListItem[]>(() => {
  const items: MessageListItem[] = [];
  const group = isGroupChat.value;
  messages.value.forEach((msg, index) => {
    const dayBreak = showDaySeparator(index);
    if (dayBreak) {
      items.push({
        id: `time-${msg.id}`,
        kind: 'time',
        createdAt: msg.createdAt,
        msg,
        showSenderAvatar: false,
      });
    }
    const previous = messages.value[index - 1];
    const continued =
      !dayBreak &&
      previous !== undefined &&
      previous.type !== 'system' &&
      previous.fromId === msg.fromId &&
      previous.mine === msg.mine;
    items.push({
      id: msg.id,
      kind: 'message',
      createdAt: msg.createdAt,
      msg,
      showSenderAvatar: group && !msg.mine && msg.type !== 'system' && !continued,
    });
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
const searchCursor = ref<{ createdAt: number; id: string } | null>(null);

/* 多选撤回 / 删除 / 转发 */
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
const forwardListRef = ref<{ scrollToTop: () => void } | null>(null);
/** .forward-row 行高 2.5rem，与邀请成员列表的 .user-picker-row 保持一致，按缩放取整后作为虚拟列表行高 */
const forwardItemSize = computed(() => Math.round(2.5 * BASE_FONT_SIZE * settings.scale));
const forwardSearchInput = ref<{ focus: () => void }>();
const FORWARD_PAGE_SIZE = 200;
let forwardLoadSeq = 0;
const forwarding = ref(false);

const chatMoreOptions = computed<DropdownOption[]>(() => [
  { key: 'search', label: '搜索消息' },
  { key: 'select', label: selectionMode.value ? '退出多选' : '多选消息' },
  {
    key: 'pin',
    label: peer.value?.pinned ? '取消置顶' : '置顶会话',
    disabled: !peer.value || peer.value.self || pinPending.isPending(peer.value.id),
  },
  dividerOption('divider-clear'),
  { ...dangerOption('清空聊天', 'clear'), disabled: messages.value.length === 0 },
]);

const friendsOpen = ref(false);
const friendsTab = ref<'add' | 'requests'>('add');
const requestCount = ref(0);
const remarkOpen = ref(false);

const draft = ref('');
let draftTimer: ReturnType<typeof setTimeout> | null = null;
let pendingDraft: { conversationId: string; content: string } | null = null;
let draftSaveQueue: Promise<void> = Promise.resolve();
let draftSaveSeq = 0;
let applyingDraft = false;
let selectSeq = 0;
const emojiOpen = ref(false);
const sending = ref(false);
const replyTarget = ref<ChatMessage | null>(null);
/** 当前打开的消息操作菜单所属消息 id，用于在菜单打开期间屏蔽底层内容的触摸命中 */
const actionMenuId = ref('');

function setActionMenu(id: string, show: boolean): void {
  if (show) {
    actionMenuId.value = id;
  } else if (actionMenuId.value === id) {
    actionMenuId.value = '';
  }
}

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

const MAX_COMPOSER_HEIGHT_REM = 12.5;

function autoResizeInput(): void {
  const input = composerInput.value;
  if (!input) return;

  input.style.height = 'auto';
  const rootSize = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
  const field = input.closest<HTMLElement>('.composer-field');
  const fieldStyle = field ? getComputedStyle(field) : null;
  const borderHeight = fieldStyle
    ? (Number.parseFloat(fieldStyle.borderTopWidth) || 0) +
      (Number.parseFloat(fieldStyle.borderBottomWidth) || 0)
    : 0;
  const maxHeight = rootSize * MAX_COMPOSER_HEIGHT_REM - borderHeight;
  input.style.height = `${Math.min(input.scrollHeight, maxHeight)}px`;
  input.style.overflowY = input.scrollHeight > maxHeight ? 'auto' : 'hidden';
}

function setContactDraft(conversationId: string, content: string): void {
  contacts.value = contacts.value.map((contact) =>
    contact.id === conversationId ? { ...contact, draft: content } : contact,
  );
  if (peer.value?.id === conversationId) peer.value = { ...peer.value, draft: content };
}

function persistDraft(): Promise<void> {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }

  const pending = pendingDraft;
  pendingDraft = null;
  if (!pending) return draftSaveQueue;

  // 串行保存，避免较早的请求晚到把清空后的草稿又写回去
  const seq = ++draftSaveSeq;
  draftSaveQueue = draftSaveQueue.then(async () => {
    try {
      const result = await chatApi.saveDraft(pending.conversationId, pending.content);
      if (seq === draftSaveSeq) setContactDraft(pending.conversationId, result.content);
    } catch {
      // 草稿保存失败不打断输入
    }
  });
  return draftSaveQueue;
}

function scheduleDraftSave(): void {
  if (!peer.value) return;
  pendingDraft = { conversationId: peer.value.id, content: draft.value };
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

watch(
  () => peer.value?.id,
  () => {
    replyTarget.value = null;
    actionMenuId.value = '';
  },
);

async function loadContacts(autoSelect = true, append = false): Promise<void> {
  if (!append && contactReorderTimer) {
    clearTimeout(contactReorderTimer);
    contactReorderTimer = null;
  }
  const seq = ++contactLoadSeq;
  if (append) contactsLoadingMore.value = true;
  else contactsLoading.value = true;

  try {
    const page = await chatApi.conversations({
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
    const page = await chatApi.conversations({
      pageSize: CONTACTS_PAGE_SIZE,
      q: contactQuery.value,
    });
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

/** 排序分组与服务端一致：文件传输助手 → 置顶 → 其他会话 */
function contactSortRank(contact: ChatContact): number {
  if (contact.self) return 0;
  return contact.pinned ? 1 : 2;
}

/**
 * 本地按置顶和最后一条消息时间重排会话列表。
 * 只调整已加载的数据，不重新请求，也不改变滚动位置。
 */
function reorderContacts(): void {
  contacts.value = [...contacts.value].sort(
    (a, b) =>
      contactSortRank(a) - contactSortRank(b) ||
      (b.lastMessage?.createdAt ?? 0) - (a.lastMessage?.createdAt ?? 0) ||
      a.id.localeCompare(b.id),
  );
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

/* ---------------------------- 会话批量操作 ---------------------------- */

function isSelectableContact(contact: ChatContact): boolean {
  return !contact.self;
}

const selectableContactIds = computed(() =>
  contacts.value.filter(isSelectableContact).map((contact) => contact.id),
);
const allContactsSelected = computed(
  () =>
    selectableContactIds.value.length > 0 &&
    selectableContactIds.value.every((id) => checkedContacts.value.has(id)),
);

function toggleContactSelectAll(): void {
  const ids = selectableContactIds.value;
  if (ids.length === 0) return;
  if (allContactsSelected.value) {
    clearContactSelection();
    return;
  }
  selectedContactIds.value = ids;
  lastSelectedContactId.value = ids[ids.length - 1] ?? '';
}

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
  selectedContactIds.value = [...selectedContactIds.value, id];
}

/** Shift 连选的区间按当前已加载的会话顺序计算 */
function selectContactRange(fromId: string, toId: string): void {
  const ids = contacts.value.filter(isSelectableContact).map((contact) => contact.id);
  const start = ids.indexOf(fromId);
  const end = ids.indexOf(toId);
  if (start < 0 || end < 0) {
    toggleContactSelection(toId);
    return;
  }

  const [from, to] = start <= end ? [start, end] : [end, start];
  const next = new Set(selectedContactIds.value);
  for (const id of ids.slice(from, to + 1)) next.add(id);

  selectedContactIds.value = [...next];
  lastSelectedContactId.value = toId;
}

function onContactClick(contact: ChatContact, event: MouseEvent): void {
  const quickSelect = event.ctrlKey || event.metaKey || event.shiftKey;

  if (!selectMode.value && !quickSelect) {
    void selectContact(contact);
    return;
  }

  // 文件传输助手不参与多选；在选择模式外仍按普通点击处理
  if (!isSelectableContact(contact)) {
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

/**
 * 触摸端长按会话：
 * - 未进入多选时：选中该项并进入多选；
 * - 已进入多选且存在选中项时：从锚点做 Shift 区间选择。
 */
function onContactLongPress(contact: ChatContact): void {
  if (!isSelectableContact(contact)) return;
  if (!selectMode.value) selectMode.value = true;
  if (selectedContactIds.value.length === 0 || !lastSelectedContactId.value) {
    if (!checkedContacts.value.has(contact.id)) toggleContactSelection(contact.id);
    lastSelectedContactId.value = contact.id;
    return;
  }
  if (selectedContactIds.value.includes(contact.id)) {
    lastSelectedContactId.value = contact.id;
    return;
  }
  selectContactRange(lastSelectedContactId.value, contact.id);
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

async function markSelectedRead(): Promise<void> {
  const ids = [...selectedContactIds.value];
  if (ids.length === 0 || batchBusy.value) return;

  batchBusy.value = true;
  const succeeded: string[] = [];
  let conversations = 0;
  try {
    const result = await chatApi.markReadBatch(ids);
    conversations += result.conversations;
    succeeded.push(...ids);
    message.success(`已标记 ${conversations} 个会话为已读`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const target = new Set(succeeded);
      contacts.value = contacts.value.map((contact) =>
        target.has(contact.id) && contact.unread > 0 ? { ...contact, unread: 0 } : contact,
      );
      if (peer.value && target.has(peer.value.id) && peer.value.unread > 0) {
        peer.value = { ...peer.value, unread: 0 };
      }
      await refreshTotalUnread();
    }
    batchBusy.value = false;
  }
}

async function toggleSelectedPinned(): Promise<void> {
  const ids = [...selectedContactIds.value];
  if (ids.length === 0 || batchBusy.value) return;

  const pinned = !selectedAllPinned.value;
  batchBusy.value = true;
  const succeeded: string[] = [];
  let updated = 0;
  try {
    const result = await chatApi.setConversationsPinnedBatch(ids, pinned);
    updated += result.updated;
    succeeded.push(...ids);
    message.success(`${pinned ? '已置顶' : '已取消置顶'} ${updated} 个会话`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const target = new Set(succeeded);
      contacts.value = contacts.value.map((contact) =>
        target.has(contact.id) ? { ...contact, pinned } : contact,
      );
      if (peer.value && target.has(peer.value.id)) peer.value = { ...peer.value, pinned };
      if (profileContact.value && target.has(profileContact.value.id)) {
        profileContact.value = { ...profileContact.value, pinned };
      }
      if (contactsScrollTop <= 8 && !contactsLoading.value) reorderContactsSoon();
      else pendingContactReorder.value = true;
    }
    batchBusy.value = false;
  }
}

async function toggleSelectedMuted(): Promise<void> {
  const ids = [...selectedContactIds.value];
  if (ids.length === 0 || batchBusy.value) return;

  const muted = !selectedAllMuted.value;
  batchBusy.value = true;
  const succeeded: string[] = [];
  let updated = 0;
  try {
    const result = await chatApi.setConversationsMutedBatch(ids, muted);
    updated += result.updated;
    succeeded.push(...ids);
    message.success(`${muted ? '已开启' : '已关闭'}勿扰（${updated} 个会话）`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const target = new Set(succeeded);
      contacts.value = contacts.value.map((contact) =>
        target.has(contact.id) ? { ...contact, muted } : contact,
      );
      if (peer.value && target.has(peer.value.id)) peer.value = { ...peer.value, muted };
      if (profileContact.value && target.has(profileContact.value.id)) {
        profileContact.value = { ...profileContact.value, muted };
      }
    }
    batchBusy.value = false;
  }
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
const profileUser = ref<ChatUserProfile | null>(null);
const profileLoading = ref(false);
const profileBusy = ref(false);
const profileOpen = ref(false);
let profileSeq = 0;

const profileTitle = computed(() => {
  if (profileUser.value?.self) return '我的信息';
  return profileContact.value ? '好友信息' : '用户信息';
});

const profileRelationLabel = computed(() => {
  const user = profileUser.value;
  if (!user || user.self) return '';
  if (user.relation === 'friend') return '已是好友';
  if (user.relation === 'pending_out') return '好友申请已发送';
  if (user.relation === 'pending_in') return '请求添加你为好友';
  return '不是好友';
});

function findDirectContact(userId: string): ChatContact | null {
  return (
    contacts.value.find((contact) => contact.type === 'direct' && contact.peerId === userId) ?? null
  );
}

/** 用会话列表里的单聊资料先填一份，避免打开资料卡时闪空白 */
function profileFromContact(contact: ChatContact): ChatUserProfile {
  return {
    id: contact.peerId,
    username: contact.username,
    displayName: contact.remark || contact.groupNickname || contact.nickname || contact.displayName,
    avatar: contact.avatar,
    online: contact.online,
    relation: contact.self ? 'none' : 'friend',
    requestId: null,
    self: contact.self,
    conversationId: contact.self ? null : contact.id,
  };
}

function openFriendProfile(contact: ChatContact): void {
  if (contact.self || contact.type !== 'direct') return;
  profileSeq += 1;
  profileContact.value = contact;
  profileUser.value = profileFromContact(contact);
  profileLoading.value = false;
  profileOpen.value = true;
}

/** 顶部会话标题：群聊打开群信息，单聊打开好友资料卡（点头像/标题统一的资料卡） */
function onHeadMainClick(): void {
  const contact = peer.value;
  if (!contact) return;
  if (contact.type === 'group') {
    openGroupInfoFor(contact);
    return;
  }
  if (!contact.self) openFriendProfile(contact);
}

/** 点击聊天里的头像：按用户 id 拉取资料与好友关系，群成员 / 消息都走这里 */
async function openUserProfile(userId: string): Promise<void> {
  if (!userId) return;
  const contact = findDirectContact(userId);
  const seq = ++profileSeq;
  profileContact.value = contact;
  profileUser.value = contact ? profileFromContact(contact) : null;
  profileLoading.value = true;
  profileOpen.value = true;
  try {
    const user = await chatApi.userProfile(userId);
    if (seq !== profileSeq) return;
    profileUser.value = user;
  } catch (error) {
    if (seq !== profileSeq) return;
    message.error((error as Error).message);
    if (!profileUser.value) profileOpen.value = false;
  } finally {
    if (seq === profileSeq) profileLoading.value = false;
  }
}

function openProfileConversation(conversationId: string): void {
  profileOpen.value = false;
  const known = contacts.value.find((contact) => contact.id === conversationId);
  if (known) {
    void selectContact(known);
    return;
  }
  void (async () => {
    try {
      const conversation = await chatApi.conversation(conversationId);
      upsertConversation(conversation);
      await selectContact(conversation);
    } catch (error) {
      message.error((error as Error).message);
    }
  })();
}

/** 加好友 / 同意申请：成功后原地把资料卡切换成好友状态 */
async function addFriendFromProfile(): Promise<void> {
  const user = profileUser.value;
  if (!user || user.self || profileBusy.value) return;
  profileBusy.value = true;
  try {
    if (user.relation === 'pending_in' && user.requestId) {
      const result = await chatApi.acceptFriendRequest(user.requestId);
      profileUser.value = {
        ...user,
        relation: 'friend',
        requestId: null,
        conversationId: result.conversation?.id ?? user.conversationId,
      };
      if (result.conversation) {
        upsertConversation(result.conversation);
        profileContact.value = result.conversation;
      }
      message.success(`你和 ${user.displayName} 已经是朋友了`);
    } else {
      const result = await chatApi.sendFriendRequest(user.id);
      if (result.accepted) {
        profileUser.value = {
          ...user,
          relation: 'friend',
          requestId: null,
          conversationId: result.conversation?.id ?? user.conversationId,
        };
        if (result.conversation) {
          upsertConversation(result.conversation);
          profileContact.value = result.conversation;
        }
        message.success(`你和 ${user.displayName} 已经是朋友了`);
      } else {
        profileUser.value = {
          ...user,
          relation: 'pending_out',
          requestId: result.request?.id ?? null,
        };
        message.success('好友申请已发送，等待对方确认');
      }
    }
    await loadRequestCount();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    profileBusy.value = false;
  }
}

async function rejectFriendFromProfile(): Promise<void> {
  const user = profileUser.value;
  if (!user?.requestId || profileBusy.value) return;
  profileBusy.value = true;
  try {
    await chatApi.rejectFriendRequest(user.requestId);
    profileUser.value = { ...user, relation: 'none', requestId: null };
    message.info('已拒绝好友申请');
    await loadRequestCount();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    profileBusy.value = false;
  }
}

function removeFriendFromProfile(): void {
  const user = profileUser.value;
  if (!user || user.self) return;
  const contact = profileContact.value ?? findDirectContact(user.id);
  if (contact) {
    profileOpen.value = false;
    removeFriend(contact);
    return;
  }
  dialog.warning({
    title: '删除朋友',
    content: `删除后你和 ${user.displayName} 的好友关系会解除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await chatApi.removeFriend(user.id);
        profileUser.value = { ...user, relation: 'none', requestId: null, conversationId: null };
        message.success('已删除朋友');
        await Promise.all([loadRequestCount(), refreshTotalUnread()]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function openContactAvatar(contact: ChatContact): void {
  if (contact.type === 'group') {
    if (peer.value?.id !== contact.id) {
      void selectContact(contact).then(() => openGroupInfoFor(contact));
    } else {
      openGroupInfoFor(contact);
    }
    return;
  }
  openFriendProfile(contact);
}

/* ---------------------------- 群聊状态 ---------------------------- */

const isGroupOwner = computed(() => isGroupChat.value && peer.value?.role === 'owner');

const groupCreateOpen = ref(false);
const groupCreateName = ref('');
const groupCreateKeyword = ref('');
const groupCreateUsers = ref<GroupMemberCandidate[]>([]);
const groupCreateSelected = ref<string[]>([]);
const groupCreateAnchor = ref<string | null>(null);
const groupCreateLoading = ref(false);
const groupCreateLoadingMore = ref(false);
const groupCreateNextCursor = ref<string | null>(null);
const groupCreateBusy = ref(false);
const groupCreateAvatarFile = ref<File | null>(null);
const groupCreateAvatarPreview = ref('');
const groupCreateAvatarInput = ref<HTMLInputElement>();
const groupCreateListRef = ref<{ scrollToTop: () => void } | null>(null);
const groupCreateMaxMembers = ref(0);
let groupCreateSearchSeq = 0;

const groupInfoOpen = ref(false);
const groupDetail = ref<GroupDetail | null>(null);
const groupDetailLoading = ref(false);
const groupNameDraft = ref('');
const groupAnnouncementDraft = ref('');
const groupEditBusy = ref(false);
const groupAvatarUploading = ref(false);
const groupAvatarInput = ref<HTMLInputElement>();
const groupNicknameOpen = ref(false);
const groupNicknameTarget = ref<ChatMember | null>(null);
const groupNicknameValue = ref('');
const groupNicknameBusy = ref(false);

const addMemberOpen = ref(false);
const addMemberKeyword = ref('');
const addMemberUsers = ref<GroupMemberCandidate[]>([]);
const addMemberSelected = ref<string[]>([]);
const addMemberAnchor = ref<string | null>(null);
const addMemberLoading = ref(false);
const addMemberLoadingMore = ref(false);
const addMemberNextCursor = ref<string | null>(null);
const addMemberBusy = ref(false);
const addMemberListRef = ref<{ scrollToTop: () => void } | null>(null);
const addMemberMaxMembers = ref(0);
let addMemberSearchSeq = 0;

const groupCreatePicked = ref<GroupMemberCandidate[]>([]);
const addMemberPicked = ref<GroupMemberCandidate[]>([]);

/** 与「添加朋友」一致：每页 50 条，滚动到底部再用游标续页 */
const GROUP_PICKER_PAGE_SIZE = 50;
/** 虚拟列表 item-size 单位是 px，必须等于 .user-picker-row 的 2.5rem 行高 */
const groupPickerItemSize = computed(() => 2.5 * BASE_FONT_SIZE * settings.scale);

function mergeConversation(fresh: ChatContact): ChatContact {
  const existing =
    contacts.value.find((contact) => contact.id === fresh.id) ??
    (peer.value?.id === fresh.id ? peer.value : null);
  return { ...fresh, draft: existing?.draft || fresh.draft };
}

function applyConversationUpdate(fresh: ChatContact): void {
  const merged = mergeConversation(fresh);
  patchContact(merged.id, merged);
  if (groupDetail.value?.conversation.id === merged.id) {
    groupDetail.value = { ...groupDetail.value, conversation: merged };
  }
}

let groupCreatePreviewUrl = '';

function revokeGroupCreatePreview(): void {
  if (!groupCreatePreviewUrl) return;
  URL.revokeObjectURL(groupCreatePreviewUrl);
  groupCreatePreviewUrl = '';
}

function resetGroupCreate(): void {
  groupCreateSearchSeq += 1;
  groupCreateName.value = '';
  groupCreateKeyword.value = '';
  groupCreateUsers.value = [];
  groupCreateSelected.value = [];
  groupCreatePicked.value = [];
  groupCreateAnchor.value = null;
  groupCreateNextCursor.value = null;
  groupCreateAvatarFile.value = null;
  groupCreateAvatarPreview.value = '';
  groupCreateLoading.value = false;
  groupCreateLoadingMore.value = false;
  groupCreateBusy.value = false;
  groupCreateMaxMembers.value = 0;
  revokeGroupCreatePreview();
  if (groupCreateAvatarInput.value) groupCreateAvatarInput.value.value = '';
}

/** 加载建群候选用户：reset 时从第一页重新拉取，否则滚动续页 */
async function loadGroupCreateUsers(reset = true): Promise<void> {
  const seq = ++groupCreateSearchSeq;
  if (reset) {
    groupCreateLoading.value = true;
    groupCreateLoadingMore.value = false;
    groupCreateAnchor.value = null;
  } else {
    groupCreateLoadingMore.value = true;
  }
  try {
    const result = await chatApi.searchGroupUsers(
      groupCreateKeyword.value.trim(),
      1,
      GROUP_PICKER_PAGE_SIZE,
      reset ? undefined : (groupCreateNextCursor.value ?? undefined),
    );
    if (seq !== groupCreateSearchSeq) return;
    groupCreateMaxMembers.value = result.maxMembers || 0;
    if (reset) {
      groupCreateUsers.value = result.items;
    } else {
      const known = new Set(groupCreateUsers.value.map((user) => user.id));
      groupCreateUsers.value = [
        ...groupCreateUsers.value,
        ...result.items.filter((user) => !known.has(user.id)),
      ];
    }
    groupCreateNextCursor.value = result.nextCursor;
  } catch (error) {
    if (seq === groupCreateSearchSeq) message.error((error as Error).message);
  } finally {
    if (seq === groupCreateSearchSeq) {
      groupCreateLoading.value = false;
      groupCreateLoadingMore.value = false;
    }
  }
}

/** 只在点搜索图标或回车时触发，输入过程中不发请求 */
function applyGroupCreateSearch(): void {
  groupCreateNextCursor.value = null;
  groupCreateListRef.value?.scrollToTop();
  void loadGroupCreateUsers();
}

function openGroupCreate(): void {
  resetGroupCreate();
  groupCreateOpen.value = true;
  void loadGroupCreateUsers();
}

function toggleGroupCreateUser(user: GroupMemberCandidate): void {
  if (groupCreateSelected.value.includes(user.id)) {
    groupCreateSelected.value = groupCreateSelected.value.filter((id) => id !== user.id);
    groupCreatePicked.value = groupCreatePicked.value.filter((item) => item.id !== user.id);
    groupCreateAnchor.value = user.id;
    return;
  }
  const limit = groupCreateMaxMembers.value;
  if (limit > 0 && groupCreateSelected.value.length + 1 >= limit) {
    message.warning(`群成员不能超过 ${limit} 人`);
    return;
  }
  groupCreateSelected.value = [...groupCreateSelected.value, user.id];
  groupCreatePicked.value = [...groupCreatePicked.value, user];
  groupCreateAnchor.value = user.id;
}

/** Shift 连选：把当前候选列表锚点到目标项之间的人追加进已选（含群主不超过上限） */
function selectGroupCreateRange(user: GroupMemberCandidate): void {
  const users = groupCreateUsers.value;
  const to = users.findIndex((item) => item.id === user.id);
  const anchor = groupCreateAnchor.value;
  const from = anchor ? users.findIndex((item) => item.id === anchor) : -1;
  if (to < 0 || from < 0) {
    toggleGroupCreateUser(user);
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  const limit = groupCreateMaxMembers.value;
  const maxSelected = limit > 0 ? Math.max(0, limit - 1) : Infinity;
  const nextIds = [...groupCreateSelected.value];
  const nextPicked = [...groupCreatePicked.value];
  let limited = false;
  for (const candidate of users.slice(start, end + 1)) {
    if (nextIds.includes(candidate.id)) continue;
    if (nextIds.length >= maxSelected) {
      limited = true;
      break;
    }
    nextIds.push(candidate.id);
    nextPicked.push(candidate);
  }
  if (limited) message.warning(`群成员不能超过 ${limit} 人`);
  groupCreateSelected.value = nextIds;
  groupCreatePicked.value = nextPicked;
  groupCreateAnchor.value = user.id;
}

function onGroupCreateUserClick(user: GroupMemberCandidate, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectGroupCreateRange(user);
    return;
  }
  toggleGroupCreateUser(user);
}

/** 触摸端长按候选用户：等价于 Shift 连选；尚未选中任何人时长按选中该项并设为锚点 */
function onGroupCreateUserLongPress(user: GroupMemberCandidate): void {
  if (groupCreateSelected.value.includes(user.id)) {
    groupCreateAnchor.value = user.id;
    return;
  }
  if (groupCreateSelected.value.length === 0 || !groupCreateAnchor.value) {
    toggleGroupCreateUser(user);
    return;
  }
  selectGroupCreateRange(user);
}

function removeGroupCreatePicked(userId: string): void {
  groupCreateSelected.value = groupCreateSelected.value.filter((id) => id !== userId);
  groupCreatePicked.value = groupCreatePicked.value.filter((item) => item.id !== userId);
}

function onGroupCreateAvatarChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;
  if (!file.type.startsWith('image/')) {
    message.warning('请选择图片文件');
    return;
  }
  revokeGroupCreatePreview();
  groupCreatePreviewUrl = URL.createObjectURL(file);
  groupCreateAvatarFile.value = file;
  groupCreateAvatarPreview.value = groupCreatePreviewUrl;
}

function clearGroupCreateAvatar(): void {
  revokeGroupCreatePreview();
  groupCreateAvatarFile.value = null;
  groupCreateAvatarPreview.value = '';
  if (groupCreateAvatarInput.value) groupCreateAvatarInput.value.value = '';
}

async function submitGroupCreate(): Promise<void> {
  if (groupCreateBusy.value) return;
  const name = groupCreateName.value.trim();
  if (!name) {
    message.warning('请输入群名称');
    return;
  }

  groupCreateBusy.value = true;
  try {
    let avatar = '';
    if (groupCreateAvatarFile.value) {
      const uploaded = await chatApi.upload(groupCreateAvatarFile.value, 'image');
      avatar = uploaded.key;
    }
    const conversation = await chatApi.createGroup({
      name,
      memberIds: groupCreateSelected.value,
      ...(avatar ? { avatar } : {}),
    });
    groupCreateOpen.value = false;
    upsertConversation(conversation);
    await selectContact(conversation);
    message.success('群聊已创建');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupCreateBusy.value = false;
  }
}

watch(groupCreateOpen, (open) => {
  if (!open) resetGroupCreate();
});

async function loadGroupDetail(): Promise<void> {
  const target = peer.value;
  if (!target || target.type !== 'group') return;
  groupDetailLoading.value = true;
  try {
    const detail = await chatApi.groupDetail(target.id);
    if (peer.value?.id !== target.id) return;
    const existing =
      contacts.value.find((contact) => contact.id === detail.conversation.id) ??
      (peer.value?.id === detail.conversation.id ? peer.value : null);
    const merged = {
      ...detail.conversation,
      draft: existing?.draft || detail.conversation.draft,
    };
    groupDetail.value = { ...detail, conversation: merged };
    groupNameDraft.value = merged.name;
    groupAnnouncementDraft.value = merged.announcement;
    patchContact(merged.id, merged);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupDetailLoading.value = false;
  }
}

function openGroupInfoFor(contact: ChatContact): void {
  if (contact.type !== 'group') return;
  groupInfoOpen.value = true;
  groupDetail.value = null;
  groupNameDraft.value = contact.name;
  groupAnnouncementDraft.value = contact.announcement;
  if (peer.value?.id === contact.id) void loadGroupDetail();
}

async function saveGroupInfo(): Promise<void> {
  const target = peer.value;
  if (!target || target.type !== 'group' || !isGroupOwner.value || groupEditBusy.value) return;
  const name = groupNameDraft.value.trim();
  if (!name) {
    message.warning('请输入群名称');
    return;
  }
  if (name.length > 30) {
    message.warning('群名称不能超过 30 个字符');
    return;
  }
  const announcement = groupAnnouncementDraft.value.trim();
  if (announcement.length > 500) {
    message.warning('群公告不能超过 500 个字符');
    return;
  }

  const current = groupDetail.value?.conversation ?? target;
  const patch: { name?: string; announcement?: string } = {};
  if (name !== current.name) patch.name = name;
  if (announcement !== current.announcement) patch.announcement = announcement;
  if (Object.keys(patch).length === 0) {
    message.info('群资料没有变化');
    return;
  }

  groupEditBusy.value = true;
  try {
    const conversation = await chatApi.updateGroup(target.id, patch);
    applyConversationUpdate(conversation);
    groupNameDraft.value = conversation.name;
    groupAnnouncementDraft.value = conversation.announcement;
    message.success('群资料已更新');
    await loadGroupDetail();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupEditBusy.value = false;
  }
}

async function onGroupAvatarChange(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;
  if (!file.type.startsWith('image/')) {
    message.warning('请选择图片文件');
    return;
  }
  const target = peer.value;
  if (!target || target.type !== 'group' || !isGroupOwner.value) return;

  groupAvatarUploading.value = true;
  try {
    const uploaded = await chatApi.upload(file, 'image');
    const conversation = await chatApi.updateGroup(target.id, { avatar: uploaded.key });
    applyConversationUpdate(conversation);
    message.success('群头像已更新');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupAvatarUploading.value = false;
  }
}

async function removeGroupAvatar(): Promise<void> {
  const target = peer.value;
  if (!target || target.type !== 'group' || !isGroupOwner.value || groupAvatarUploading.value) {
    return;
  }
  groupAvatarUploading.value = true;
  try {
    const conversation = await chatApi.updateGroup(target.id, { avatar: '' });
    applyConversationUpdate(conversation);
    message.success('群头像已移除');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupAvatarUploading.value = false;
  }
}

function resetAddMember(): void {
  addMemberSearchSeq += 1;
  addMemberKeyword.value = '';
  addMemberUsers.value = [];
  addMemberSelected.value = [];
  addMemberPicked.value = [];
  addMemberAnchor.value = null;
  addMemberNextCursor.value = null;
  addMemberLoading.value = false;
  addMemberLoadingMore.value = false;
  addMemberBusy.value = false;
  addMemberMaxMembers.value = 0;
}

/** 加载可邀请用户：reset 时从第一页重新拉取，否则滚动续页 */
async function loadAddMemberUsers(reset = true): Promise<void> {
  const target = peer.value;
  if (!target || target.type !== 'group') return;
  const seq = ++addMemberSearchSeq;
  if (reset) {
    addMemberLoading.value = true;
    addMemberLoadingMore.value = false;
    addMemberAnchor.value = null;
  } else {
    addMemberLoadingMore.value = true;
  }
  try {
    const result = await chatApi.groupCandidates(
      target.id,
      addMemberKeyword.value.trim(),
      1,
      GROUP_PICKER_PAGE_SIZE,
      reset ? undefined : (addMemberNextCursor.value ?? undefined),
    );
    if (seq !== addMemberSearchSeq || peer.value?.id !== target.id) return;
    addMemberMaxMembers.value = result.maxMembers || 0;
    if (reset) {
      addMemberUsers.value = result.items;
    } else {
      const known = new Set(addMemberUsers.value.map((user) => user.id));
      addMemberUsers.value = [
        ...addMemberUsers.value,
        ...result.items.filter((user) => !known.has(user.id)),
      ];
    }
    addMemberNextCursor.value = result.nextCursor;
  } catch (error) {
    if (seq === addMemberSearchSeq) message.error((error as Error).message);
  } finally {
    if (seq === addMemberSearchSeq) {
      addMemberLoading.value = false;
      addMemberLoadingMore.value = false;
    }
  }
}

function applyAddMemberSearch(): void {
  addMemberNextCursor.value = null;
  addMemberListRef.value?.scrollToTop();
  void loadAddMemberUsers();
}

function openAddMember(): void {
  resetAddMember();
  addMemberOpen.value = true;
  void loadAddMemberUsers();
}

function toggleAddMemberUser(user: GroupMemberCandidate): void {
  if (addMemberSelected.value.includes(user.id)) {
    addMemberSelected.value = addMemberSelected.value.filter((id) => id !== user.id);
    addMemberPicked.value = addMemberPicked.value.filter((item) => item.id !== user.id);
    addMemberAnchor.value = user.id;
    return;
  }
  const limit = addMemberMaxMembers.value || groupDetail.value?.maxMembers || 0;
  const existing = groupDetail.value?.members.length ?? 0;
  if (limit > 0 && existing + addMemberSelected.value.length + 1 > limit) {
    message.warning(`群成员不能超过 ${limit} 人`);
    return;
  }
  addMemberSelected.value = [...addMemberSelected.value, user.id];
  addMemberPicked.value = [...addMemberPicked.value, user];
  addMemberAnchor.value = user.id;
}

/** Shift 连选：把当前候选列表锚点到目标项之间的人追加进已选（含现有成员不超过上限） */
function selectAddMemberRange(user: GroupMemberCandidate): void {
  const users = addMemberUsers.value;
  const to = users.findIndex((item) => item.id === user.id);
  const anchor = addMemberAnchor.value;
  const from = anchor ? users.findIndex((item) => item.id === anchor) : -1;
  if (to < 0 || from < 0) {
    toggleAddMemberUser(user);
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  const limit = addMemberMaxMembers.value || groupDetail.value?.maxMembers || 0;
  const existing = groupDetail.value?.members.length ?? 0;
  const maxSelected = limit > 0 ? Math.max(0, limit - existing) : Infinity;
  const nextIds = [...addMemberSelected.value];
  const nextPicked = [...addMemberPicked.value];
  let limited = false;
  for (const candidate of users.slice(start, end + 1)) {
    if (nextIds.includes(candidate.id)) continue;
    if (nextIds.length >= maxSelected) {
      limited = true;
      break;
    }
    nextIds.push(candidate.id);
    nextPicked.push(candidate);
  }
  if (limited) message.warning(`群成员不能超过 ${limit} 人`);
  addMemberSelected.value = nextIds;
  addMemberPicked.value = nextPicked;
  addMemberAnchor.value = user.id;
}

function onAddMemberUserClick(user: GroupMemberCandidate, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectAddMemberRange(user);
    return;
  }
  toggleAddMemberUser(user);
}

/** 触摸端长按候选用户：等价于 Shift 连选；尚未选中任何人时长按选中该项并设为锚点 */
function onAddMemberUserLongPress(user: GroupMemberCandidate): void {
  if (addMemberSelected.value.includes(user.id)) {
    addMemberAnchor.value = user.id;
    return;
  }
  if (addMemberSelected.value.length === 0 || !addMemberAnchor.value) {
    toggleAddMemberUser(user);
    return;
  }
  selectAddMemberRange(user);
}

function removeAddMemberPicked(userId: string): void {
  addMemberSelected.value = addMemberSelected.value.filter((id) => id !== userId);
  addMemberPicked.value = addMemberPicked.value.filter((item) => item.id !== userId);
}

watch(addMemberOpen, (open) => {
  if (!open) resetAddMember();
});

async function submitAddMembers(): Promise<void> {
  const target = peer.value;
  if (!target || target.type !== 'group' || addMemberBusy.value) return;
  if (addMemberSelected.value.length === 0) {
    message.warning('请选择要邀请的成员');
    return;
  }
  addMemberBusy.value = true;
  try {
    const result = await chatApi.addGroupMembers(target.id, addMemberSelected.value);
    applyConversationUpdate(result.conversation);
    addMemberOpen.value = false;
    message.success(`已邀请 ${result.added} 位成员`);
    await loadGroupDetail();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    addMemberBusy.value = false;
  }
}

function canEditGroupNickname(member: ChatMember): boolean {
  return member.userId === me.value || isGroupOwner.value;
}

function openGroupNickname(member: ChatMember): void {
  if (!canEditGroupNickname(member)) return;
  groupNicknameTarget.value = member;
  groupNicknameValue.value = member.nickname ?? '';
  groupNicknameOpen.value = true;
}

async function submitGroupNickname(): Promise<void> {
  const target = peer.value;
  const member = groupNicknameTarget.value;
  if (!target || target.type !== 'group' || !member || groupNicknameBusy.value) return;
  const nickname = groupNicknameValue.value.trim();
  if (nickname.length > 32) {
    message.warning('群昵称不能超过 32 个字符');
    return;
  }

  groupNicknameBusy.value = true;
  try {
    const result =
      member.userId === me.value
        ? await chatApi.setMyGroupNickname(target.id, nickname)
        : await chatApi.setGroupMemberNickname(target.id, member.userId, nickname);
    if (groupDetail.value) {
      groupDetail.value = {
        ...groupDetail.value,
        members: groupDetail.value.members.map((item) =>
          item.userId === member.userId
            ? { ...item, nickname: result.nickname, displayName: result.displayName }
            : item,
        ),
      };
    }
    if (peer.value?.id === target.id) {
      const updates = messages.value.filter((msg) => msg.fromId === member.userId);
      if (updates.length > 0) {
        const name = result.displayName || result.nickname;
        if (name) {
          messages.value = messages.value.map((msg) =>
            msg.fromId === member.userId ? { ...msg, fromName: name } : msg,
          );
          searchResults.value = searchResults.value.map((msg) =>
            msg.fromId === member.userId ? { ...msg, fromName: name } : msg,
          );
          if (peer.value.lastMessage?.fromId === member.userId) {
            patchContact(target.id, {
              lastMessage: { ...peer.value.lastMessage, fromName: name },
            });
          }
        }
      }
    }
    groupNicknameOpen.value = false;
    message.success(result.nickname ? '群昵称已保存' : '群昵称已清除');
    await loadGroupDetail();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupNicknameBusy.value = false;
  }
}

function removeGroupMember(member: ChatMember): void {
  const target = peer.value;
  if (!target || target.type !== 'group' || !isGroupOwner.value) return;
  const conversationId = target.id;
  dialog.warning({
    title: '移出成员',
    content: `确定将 ${member.displayName} 移出群聊吗？`,
    positiveText: '移出',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await chatApi.removeGroupMember(conversationId, member.userId);
        applyConversationUpdate(result.conversation);
        message.success('已移出成员');
        await loadGroupDetail();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function transferGroup(member: ChatMember): void {
  const target = peer.value;
  if (!target || target.type !== 'group' || !isGroupOwner.value) return;
  const conversationId = target.id;
  dialog.warning({
    title: '转让群主',
    content: `确定把群主转让给 ${member.displayName} 吗？转让后你将成为普通成员。`,
    positiveText: '转让',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const conversation = await chatApi.transferGroup(conversationId, member.userId);
        applyConversationUpdate(conversation);
        message.success('已转让群主');
        await loadGroupDetail();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function leaveGroup(): void {
  const target = peer.value;
  if (!target || target.type !== 'group') return;
  if (isGroupOwner.value) {
    message.warning('你是群主，请先转让群主或解散群聊');
    return;
  }
  const conversationId = target.id;
  dialog.warning({
    title: '退出群聊',
    content: `确定退出「${target.displayName}」吗？退出后将不再接收该群消息。`,
    positiveText: '退出',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await chatApi.leaveGroup(conversationId);
        groupInfoOpen.value = false;
        removeConversationLocal(new Set([conversationId]));
        message.success('已退出群聊');
        void refreshTotalUnread();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function dissolveGroup(): void {
  const target = peer.value;
  if (!target || target.type !== 'group' || !isGroupOwner.value) return;
  const conversationId = target.id;
  dialog.warning({
    title: '解散群聊',
    content: `确定解散「${target.displayName}」吗？所有成员的该群聊天都会消失，此操作不可恢复。`,
    positiveText: '解散',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await chatApi.dissolveGroup(conversationId);
        groupInfoOpen.value = false;
        removeConversationLocal(new Set([conversationId]));
        message.success('群聊已解散');
        void refreshTotalUnread();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function chatFromProfile(): void {
  const conversationId = profileUser.value?.conversationId ?? profileContact.value?.id;
  if (conversationId) openProfileConversation(conversationId);
  else profileOpen.value = false;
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
  if (!contact || contact.self || contact.type !== 'direct') return;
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
  if (groupDetail.value?.conversation.id === target.id) {
    groupDetail.value = {
      ...groupDetail.value,
      conversation: apply(groupDetail.value.conversation, muted),
    };
  }

  try {
    if (target.type === 'group') {
      await chatApi.setGroupMuted(target.id, muted);
    } else {
      await chatApi.setFriendMuted(target.peerId, muted);
    }
    message.success(muted ? '已开启勿扰模式' : '已关闭勿扰模式');
  } catch (error) {
    contacts.value = contacts.value.map((item) =>
      item.id === target.id ? apply(item, target.muted) : item,
    );
    if (peer.value?.id === target.id) peer.value = apply(peer.value, target.muted);
    if (profileContact.value?.id === target.id) {
      profileContact.value = apply(profileContact.value, target.muted);
    }
    if (groupDetail.value?.conversation.id === target.id) {
      groupDetail.value = {
        ...groupDetail.value,
        conversation: apply(groupDetail.value.conversation, target.muted),
      };
    }
    message.error((error as Error).message);
  } finally {
    mutePending.finish(target.id);
  }
}

async function togglePinned(contact: ChatContact | null = peer.value): Promise<void> {
  const target = contact;
  if (!target || target.self || !pinPending.start(target.id)) return;

  const pinned = !target.pinned;
  const apply = (item: ChatContact, value: boolean): ChatContact => ({
    ...item,
    pinned: value,
  });
  const applyLocal = (value: boolean): void => {
    contacts.value = contacts.value.map((item) =>
      item.id === target.id ? apply(item, value) : item,
    );
    if (peer.value?.id === target.id) peer.value = apply(peer.value, value);
    if (profileContact.value?.id === target.id) {
      profileContact.value = apply(profileContact.value, value);
    }
    if (groupDetail.value?.conversation.id === target.id) {
      groupDetail.value = {
        ...groupDetail.value,
        conversation: apply(groupDetail.value.conversation, value),
      };
    }
    if (contactsScrollTop <= 8 && !contactsLoading.value) reorderContactsSoon();
    else pendingContactReorder.value = true;
  };

  applyLocal(pinned);

  try {
    await chatApi.setConversationPinned(target.id, pinned);
    message.success(pinned ? '已置顶会话' : '已取消置顶');
  } catch (error) {
    applyLocal(target.pinned);
    message.error((error as Error).message);
  } finally {
    pinPending.finish(target.id);
  }
}

function applyRemark(contact: ChatContact, remark: string): ChatContact {
  return {
    ...contact,
    remark,
    displayName: remark || contact.groupNickname || contact.nickname || contact.username,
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

/** 本地构造清空后的会话预览，和服务端列表里的占位消息保持一致（脱敏发送者） */
function threadPreviewMessage(
  conversationId: string,
  kind: 'cleared',
  content: string,
  createdAt: number,
): ChatMessage {
  return {
    id: `thread:${kind}`,
    conversationId,
    fromId: '',
    fromName: '',
    fromAvatar: '',
    type: 'system',
    content,
    fileUrl: '',
    thumbUrl: '',
    size: 0,
    name: '',
    duration: 0,
    replyTo: null,
    createdAt,
    mine: false,
  };
}

/** 会话列表里的最后一条消息预览 */
function previewText(contact: ChatContact): string {
  const last = contact.lastMessage;
  if (!last) return '';
  const text = chatPreview(last);
  if (contact.draft) return text;
  if (last.mine) return `您：${text}`;
  if (contact.type === 'group' && last.type !== 'system' && last.fromName) {
    return `${last.fromName}：${text}`;
  }
  return text;
}

/** 会话不在已加载范围内时按 id 补一条，而不是整表重拉 */
function upsertConversation(conversation: ChatConversation): void {
  const existing = contacts.value.find((contact) => contact.id === conversation.id);
  if (existing) {
    patchContact(conversation.id, {
      ...conversation,
      draft: existing.draft || conversation.draft,
    });
    return;
  }

  const keyword = contactQuery.value.trim().toLowerCase();
  if (
    keyword &&
    !conversation.displayName.toLowerCase().includes(keyword) &&
    !conversation.username.toLowerCase().includes(keyword) &&
    !conversation.groupNickname.toLowerCase().includes(keyword)
  ) {
    return;
  }

  contacts.value = [...contacts.value, conversation];
  contactsTotal.value += 1;
  reorderContactsSoon();
}

/** 添加好友 / 对方同意申请时只改本地列表，不重新拉取联系人 */
function upsertContact(user: ChatUser, conversation?: ChatConversation): void {
  if (conversation) {
    upsertConversation(conversation);
    return;
  }

  // 没附带会话时（旧路径兜底），尝试按对方用户匹配已有单聊
  const existing = contacts.value.find(
    (contact) => contact.type === 'direct' && contact.peerId === user.id,
  );
  if (existing) {
    patchContact(existing.id, {
      username: user.username,
      nickname: user.displayName,
      displayName: existing.remark || existing.groupNickname || user.displayName,
      avatar: user.avatar,
      online: user.online,
    });
    return;
  }
  void refreshContactsInPlace();
}

async function onFriendsChanged(friend?: ChatUser, conversation?: ChatConversation): Promise<void> {
  if (friend || conversation) upsertContact(friend ?? ({} as ChatUser), conversation);
  await loadRequestCount();
}

/** 从通知中心点进来时，定位到指定会话或「新的朋友」 */
async function applyChatIntent(): Promise<void> {
  const target = chatIntent.intent;
  if (!target) return;
  chatIntent.consume(target.token);

  if (target.tab) {
    openFriends(target.tab);
    return;
  }

  // 已经在看这个会话时不要重新加载，否则会把上滑查历史的人拉回底部
  if (target.conversationId && peer.value?.id === target.conversationId) return;

  if (!target.conversationId) return;
  let contact = contacts.value.find((item) => item.id === target.conversationId);
  if (!contact) {
    try {
      contact = await chatApi.conversation(target.conversationId);
      upsertConversation(contact);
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
  if (!target || target.self || target.type !== 'direct' || !target.peerId) return;

  dialog.warning({
    title: '删除朋友',
    content: `删除后你和 ${target.displayName} 的好友关系会解除，双方聊天记录也会全部清空。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await chatApi.removeFriend(target.peerId);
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
    pendingDraft = { conversationId: peer.value.id, content: draft.value };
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
  if (switching) replyTarget.value = null;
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
  if (switching) {
    // 消息搜索按会话生效：切换会话时清空关键词和日期条件，避免带到新会话
    searchQuery.value = '';
    searchFrom.value = '';
    searchTo.value = '';
    searchHasMore.value = false;
    searchCursor.value = null;
  }
  selectionMode.value = false;
  selectedIds.value = [];
  groupInfoOpen.value = false;
  addMemberOpen.value = false;
  groupDetail.value = null;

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
    scrollToBottom();
    if (isActivelyViewing(contact.id)) markConversationRead(contact.id);
    void refreshTotalUnread();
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
  const first = messages.value[0];
  if (!first) return;

  loadingOlder.value = true;
  // 先等两帧让虚拟列表把视口同步到当前 scrollTop，再记录锚点
  await nextFrame();
  await nextFrame();
  const anchor = captureMessageAnchor();

  try {
    const older = await chatApi.messages(peer.value.id, {
      before: first.createdAt,
      beforeId: first.id,
      limit: 50,
    });
    if (older.length === 0) {
      hasMore.value = false;
      return;
    }

    const known = new Set(messages.value.map((msg) => msg.id));
    const next = [...older.filter((msg) => !known.has(msg.id)), ...messages.value];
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
  const last = messages.value.at(-1);
  if (!last) return;

  loadingNewer.value = true;
  newerCooldown = true;
  try {
    const newer = await chatApi.messages(target.id, {
      after: last.createdAt,
      afterId: last.id,
      limit: 50,
    });
    if (peer.value?.id !== target.id) return;

    if (newer.length === 0) {
      hasNewer.value = false;
      return;
    }

    const known = new Set(messages.value.map((msg) => msg.id));
    messages.value = [...messages.value, ...newer.filter((msg) => !known.has(msg.id))];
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
  // VirtualList 会在行高测量/图片加载期间持续贴住底部，直到用户主动滚动
  void messagesListRef.value?.scrollToBottom(smooth);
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
    if (isActivelyViewing(target.id)) markConversationRead(target.id);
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
  if (key === 'pin') {
    void togglePinned();
    return;
  }
  if (key === 'clear') clearConversation();
}

async function nudgePeer(): Promise<void> {
  const target = peer.value;
  if (!target || target.self || target.type !== 'direct') return;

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
  if (msg.type === 'system') return [];
  const options: DropdownOption[] = [
    { key: 'select', label: '选中' },
    { key: 'reply', label: '回复' },
    { key: 'forward', label: '转发' },
  ];
  if (msg.fileUrl && (msg.type === 'image' || msg.type === 'file')) {
    options.push({ key: 'download', label: '下载' });
  }
  if (msg.type === 'text') options.push({ key: 'edit', label: '编辑' });
  if (msg.mine) {
    options.push(dividerOption('divider-recall'));
    options.push(
      isSelfChat.value ? dangerOption('删除', 'delete') : dangerOption('撤回', 'recall'),
    );
  }
  return options;
}

function onMessageAction(msg: ChatMessage, key: string | number): void {
  if (key === 'select') {
    selectionMode.value = true;
    selectedIds.value = [msg.id];
    messageAnchor.value = msg.id;
    searchMode.value = false;
    searchOpen.value = false;
    actionMenuId.value = '';
    return;
  }
  if (key === 'reply') {
    startReply(msg);
    return;
  }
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
  if (key === 'delete') {
    selectedIds.value = [msg.id];
    deleteSelected();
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

function startReply(msg: ChatMessage): void {
  if (msg.type === 'system') return;
  replyTarget.value = msg;
  void nextTick(() => {
    composerInput.value?.focus();
    autoResizeInput();
  });
}

function cancelReply(): void {
  replyTarget.value = null;
  composerInput.value?.focus();
}

function replyPreviewLabel(reply: ChatReplyTo): string {
  if (reply.recalled) return '消息已撤回';
  if (!reply.available) return '原消息不可查看';
  return reply.preview || '消息';
}

function canJumpReply(reply: ChatReplyTo): boolean {
  return reply.available && !reply.recalled && reply.createdAt > 0;
}

async function jumpToReply(reply: ChatReplyTo): Promise<void> {
  if (!canJumpReply(reply)) return;
  if (messages.value.some((item) => item.id === reply.id)) {
    await flashMessage(reply.id);
    return;
  }
  await jumpToMessage({ id: reply.id, createdAt: reply.createdAt });
}

/** 「编辑」只是把消息内容放进输入框，不会修改原消息 */
function fillComposerFromMessage(msg: ChatMessage): void {
  draft.value = msg.content;
  // 在点击事件调用栈里同步聚焦，避免移动端把 nextTick 里的 focus 当成非用户触发而拦住键盘
  composerInput.value?.focus();
  void nextTick(autoResizeInput);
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
    const last = page[page.length - 1];
    searchCursor.value = last ? { createdAt: last.createdAt, id: last.id } : null;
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
      before: searchCursor.value.createdAt,
      beforeId: searchCursor.value.id,
      limit: 100,
    });
    if (peer.value?.id !== target.id) return;

    const older = [...results].reverse();
    const known = new Set(searchResults.value.map((item) => item.id));
    searchResults.value = [...searchResults.value, ...older.filter((item) => !known.has(item.id))];
    searchHasMore.value = results.length === 100;
    const last = older[older.length - 1];
    if (last) searchCursor.value = { createdAt: last.createdAt, id: last.id };
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    searchLoadingMore.value = false;
  }
}

async function flashMessage(id: string): Promise<void> {
  await nextTick();
  const list = messagesListRef.value;
  if (!list) return;

  list.scrollToKey(id);
  await nextTick();
  const container = list.getScrollContainer();
  const el = container?.querySelector<HTMLElement>(`[data-vl-key="${id}"]`);
  if (container && el) {
    const delta = el.getBoundingClientRect().top - container.getBoundingClientRect().top;
    container.scrollTop += delta - container.clientHeight / 2 + el.offsetHeight / 2;
    el.classList.add('flash');
    window.setTimeout(() => el.classList.remove('flash'), 1800);
  }
}

/** 从搜索结果 / 回复引用跳回会话里的那条消息，并短暂高亮 */
async function jumpToMessage(target: { id: string; createdAt: number }): Promise<void> {
  const current = peer.value;
  if (!current) return;

  searchMode.value = false;
  selectionMode.value = false;
  selectedIds.value = [];
  loading.value = true;
  suppressAutoLoad = true;

  try {
    // 目标前后各取 25 条，这样目标能滚到视口中间，也能看到上下文。
    // older 用目标元组的上界（严格小于 successor）来把目标消息本身包含进来。
    const beforeSuccessor = ulidSuccessor(target.id);
    const [older, newer] = await Promise.all([
      beforeSuccessor
        ? chatApi.messages(current.id, {
            before: target.createdAt,
            beforeId: beforeSuccessor,
            limit: 25,
          })
        : chatApi.messages(current.id, { before: target.createdAt + 1, limit: 25 }),
      chatApi.messages(current.id, {
        after: target.createdAt,
        afterId: target.id,
        limit: 25,
      }),
    ]);
    if (peer.value?.id !== current.id) return;

    const known = new Set<string>();
    messages.value = [...older, ...newer]
      .filter((msg) => (known.has(msg.id) ? false : (known.add(msg.id), true)))
      .slice(-WINDOW_SIZE);
    hasMore.value = older.length >= 25;
    hasNewer.value = newer.length >= 25;
    stickToBottom.value = false;
    newMessageCount.value = 0;

    await flashMessage(target.id);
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
    const pool = (searchMode.value ? searchResults.value : messages.value).filter(
      (msg) => msg.type !== 'system',
    );
    const list = pool.map((msg) => msg.id);
    const from = list.indexOf(messageAnchor.value);
    const to = list.indexOf(id);
    if (from >= 0 && to >= 0) {
      const start = Math.min(from, to);
      const end = Math.max(from, to);
      selectedIds.value = list.slice(start, end + 1);
      messageAnchor.value = id;
      return;
    }
  }

  if (selectedSet.value.has(id)) {
    selectedIds.value = selectedIds.value.filter((item) => item !== id);
    messageAnchor.value = id;
    return;
  }
  selectedIds.value = [...selectedIds.value, id];
  messageAnchor.value = id;
}

function onMessageClick(msg: ChatMessage, event: MouseEvent): void {
  if (msg.type === 'system') return;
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

/** 触摸端长按消息：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onMessageLongPress(msg: ChatMessage): void {
  if (msg.type === 'system') return;
  if (!selectionMode.value || selectedIds.value.length === 0 || !messageAnchor.value) return;
  if (selectedSet.value.has(msg.id)) {
    messageAnchor.value = msg.id;
    return;
  }
  toggleMessageSelected(msg.id, true);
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
  (searchMode.value ? searchResults.value : messages.value).filter((msg) => msg.type !== 'system'),
);
const allVisibleMessagesSelected = computed(() => {
  const pool = visibleMessagePool.value;
  return pool.length > 0 && pool.every((msg) => selectedSet.value.has(msg.id));
});

function selectAllVisible(): void {
  const pool = visibleMessagePool.value;
  selectedIds.value = pool.map((msg) => msg.id);
  messageAnchor.value = null;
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

/** 按当前展示顺序收集选中的消息 ID，避免依赖点击顺序 */
function selectedMessageIds(): string[] {
  const selected = selectedSet.value;
  return visibleMessagePool.value.filter((msg) => selected.has(msg.id)).map((msg) => msg.id);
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
      const succeeded: string[] = [];
      const updatedMessages: ChatMessage[] = [];
      let recalled = 0;
      try {
        const batch = own.map((msg) => msg.id);
        const result = await chatApi.recall(target.id, batch);
        const recalledIds = result.recalled ?? [];
        recalled += recalledIds.length;
        if (result.messages?.length) updatedMessages.push(...result.messages);
        succeeded.push(...recalledIds);
        if (recalled > 0) message.success(`已撤回 ${recalled} 条消息`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (updatedMessages.length) applyMessageUpdates(target.id, updatedMessages);
        if (succeeded.length > 0) {
          const done = new Set(succeeded);
          selectedIds.value = selectedIds.value.filter((id) => !done.has(id));
          if (selectedIds.value.length === 0) selectionMode.value = false;
          void refreshTotalUnread();
        }
      }
    },
  });
}

/** 文件传输助手：彻底删除选中消息，无撤回提示 */
function deleteSelected(): void {
  const target = peer.value;
  if (!target?.self) return;
  const own = messages.value.filter((msg) => msg.mine && selectedSet.value.has(msg.id));
  if (own.length === 0) {
    message.warning('没有可删除的消息');
    return;
  }

  const skipped = selectedIds.value.length - own.length;
  dialog.warning({
    title: '删除消息',
    content:
      skipped > 0
        ? `删除 ${own.length} 条消息，跳过 ${skipped} 条系统消息？`
        : `删除选中的 ${own.length} 条消息？`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await chatApi.deleteMessages(
          target.id,
          own.map((msg) => msg.id),
        );
        applyDeletedState(
          target.id,
          result.deleted ?? [],
          result.messages ?? [],
          result.conversation ?? null,
        );
        if ((result.deleted ?? []).length > 0) {
          message.success(`已删除 ${result.deleted.length} 条消息`);
        }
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
    content:
      target.type === 'group'
        ? '将清空你在本群聊中看到的聊天记录，其他成员不受影响，此操作不可恢复。'
        : `将清空你在与「${target.displayName}」的聊天中看到的记录，对方仍可看到这些消息，此操作不可恢复。`,
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await chatApi.clear(target.id);
        applyClearedState(target.id, result.clearedAt, result.clearedId ?? '');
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
    forwardListRef.value?.scrollToTop();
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
    const page = await chatApi.conversations({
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

function applyForwardSearch(): void {
  forwardQuery.value = forwardFilter.value.trim();
  forwardTargetId.value = '';
  forwardResults.value = [];
  forwardTotal.value = 0;
  forwardNextCursor.value = null;
  forwardListRef.value?.scrollToTop();
  void loadForwardContacts(true);
}

async function doForward(): Promise<void> {
  const target = peer.value;
  const targetId = forwardTargetId.value;
  const ids = selectedMessageIds();
  if (!target || !targetId || ids.length === 0) return;

  forwarding.value = true;
  let forwardedTotal = 0;
  let lastForwarded: ChatMessage | undefined;
  try {
    const result = await chatApi.forward(target.id, targetId, ids);
    forwardedTotal += result.forwarded;
    const forwarded = result.messages.at(-1);
    if (forwarded) lastForwarded = forwarded;
    message.success(`已转发 ${forwardedTotal} 条消息`);
    forwardOpen.value = false;
    selectionMode.value = false;
    selectedIds.value = [];
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    // 本地更新被转发联系人的预览，不重拉联系人列表
    if (lastForwarded) {
      patchContact(targetId, { lastMessage: lastForwarded });
      if (contactsScrollTop <= 8 && !contactsLoading.value) reorderContactsSoon();
      else pendingContactReorder.value = true;
    }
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

/** 撤回 / 更新消息：保留原 ID 和顺序，原地替换消息内容，并同步联系人预览与未读数 */
function applyMessageUpdates(
  conversationId: string,
  updates: ChatMessage[],
  unread?: number,
): void {
  if (updates.length === 0 && unread === undefined) return;
  const byId = new Map(updates.map((msg) => [msg.id, msg]));
  const currentReply = replyTarget.value;
  if (currentReply && peer.value?.id === conversationId) {
    const updated = byId.get(currentReply.id);
    if (updated && updated.type === 'system') {
      replyTarget.value = null;
      message.info('回复的消息已撤回');
    }
  }
  if (peer.value?.id === conversationId) {
    if (updates.length > 0) {
      messages.value = messages.value.map((msg) => byId.get(msg.id) ?? msg);
      searchResults.value = searchResults.value.map((msg) => byId.get(msg.id) ?? msg);
      selectedIds.value = selectedIds.value.filter((id) => !byId.has(id));
    }
  }
  const contact =
    contacts.value.find((item) => item.id === conversationId) ??
    (peer.value?.id === conversationId ? peer.value : null);
  const last = contact?.lastMessage;
  const patch: Partial<ChatContact> = {};
  if (last) {
    const updated = byId.get(last.id);
    if (updated) patch.lastMessage = updated;
  }
  if (typeof unread === 'number') patch.unread = unread;
  if (Object.keys(patch).length > 0) patchContact(conversationId, patch);
}

/** 文件传输助手删除消息后：移除被删消息，应用引用回复更新与会话预览 */
function applyDeletedState(
  conversationId: string,
  deletedIds: string[],
  updates: ChatMessage[] = [],
  conversation: ChatContact | null = null,
): void {
  const deleted = new Set(deletedIds);
  const byId = new Map(updates.map((msg) => [msg.id, msg]));
  if (peer.value?.id === conversationId) {
    const apply = (msg: ChatMessage) => byId.get(msg.id) ?? msg;
    const next = messages.value.filter((msg) => !deleted.has(msg.id)).map(apply);
    messages.value = next;
    searchResults.value = searchResults.value.filter((msg) => !deleted.has(msg.id)).map(apply);
    if (replyTarget.value && deleted.has(replyTarget.value.id)) {
      replyTarget.value = null;
    }
    selectedIds.value = selectedIds.value.filter((id) => !deleted.has(id));
    if (selectedIds.value.length === 0) selectionMode.value = false;
    if (next.length === 0 && hasMore.value) {
      hasMore.value = false;
      hasNewer.value = false;
      void reloadLatest();
    }
  }
  if (conversation) {
    patchContact(conversationId, {
      lastMessage: conversation.lastMessage,
      unread: conversation.unread,
    });
  } else {
    void refreshConversation(conversationId);
  }
  void refreshTotalUnread();
}

/** 清空会话后本地更新预览；selfAction 为 true 时强制覆盖，处理推送先到的情况 */
function applyClearPreview(
  conversationId: string,
  selfAction = false,
  clearedAt = 0,
  clearedId = '',
): void {
  const contact =
    peer.value?.id === conversationId
      ? peer.value
      : contacts.value.find((item) => item.id === conversationId);
  const last = contact?.lastMessage;
  if (!selfAction && last?.id === 'thread:cleared') return;
  // 清空期间并发到达的新消息仍然可见，不要用清空占位覆盖它的预览
  if (
    last &&
    last.id !== 'thread:cleared' &&
    clearedAt > 0 &&
    isMessageAfterWatermark(last, clearedAt, clearedId)
  ) {
    return;
  }
  // 重复清空时保留原有清空提示时间，和服务端会话预览一致
  const previewAt =
    last?.id === 'thread:cleared'
      ? last.createdAt
      : clearedAt || last?.createdAt || Date.now();
  patchContact(conversationId, {
    lastMessage: threadPreviewMessage(conversationId, 'cleared', '聊天记录已清空', previewAt),
  });
}

/** 应用清空水位：丢弃清空前/水位内的消息，保留并发产生的新消息 */
function applyClearedState(conversationId: string, clearedAt: number, clearedId: string): void {
  if (peer.value?.id === conversationId) {
    const keep = (msg: ChatMessage) => isMessageAfterWatermark(msg, clearedAt, clearedId);
    const kept = messages.value.filter(keep);
    messages.value = kept;
    searchResults.value = searchResults.value.filter(keep);
    if (kept.length === 0) {
      replyTarget.value = null;
      hasMore.value = false;
      hasNewer.value = false;
      stickToBottom.value = true;
      newMessageCount.value = 0;
      searchMode.value = false;
      selectionMode.value = false;
      selectedIds.value = [];
    } else {
      hasMore.value = false;
      hasNewer.value = false;
      if (replyTarget.value && !kept.some((msg) => msg.id === replyTarget.value?.id)) {
        replyTarget.value = null;
      }
      const keptIds = new Set(kept.map((msg) => msg.id));
      selectedIds.value = selectedIds.value.filter((id) => keptIds.has(id));
      if (selectedIds.value.length === 0) selectionMode.value = false;
      if (stickToBottom.value) scrollToBottom();
    }
  }
  applyClearPreview(conversationId, true, clearedAt, clearedId);
  void refreshTotalUnread();
}

/** 新会话不在已加载范围内时按 id 补一条，而不是整表重拉 */
async function ensureContactLoaded(
  id: string,
  incoming?: ChatMessage,
  unread?: number,
): Promise<void> {
  try {
    const contact = await chatApi.conversation(id);
    if (contacts.value.some((item) => item.id === id)) return;
    // 这个会话本来就在总数里，只是没加载到当前分页
    // 先追加到末尾不会影响正在阅读的位置；回到顶部时再本地重排
    contacts.value = [
      ...contacts.value,
      {
        ...contact,
        ...(incoming ? { lastMessage: incoming } : {}),
        ...(unread !== undefined ? { unread } : {}),
      },
    ];
    if (contactsScrollTop <= 8) reorderContacts();
    else pendingContactReorder.value = true;
  } catch {
    // 拿不到就等下一次同步
  }
}

/** 仅在用户确实正在查看该会话时标记已读；后台/最小化时保留未读 */
function markConversationRead(id: string): void {
  if (!peer.value || peer.value.id !== id) return;
  patchContact(id, { unread: 0 });
  void notifications.markRef('chat', id);
  void chatApi
    .read(id)
    .catch(() => undefined)
    .finally(() => {
      if (peer.value?.id === id) void refreshTotalUnread();
    });
}

function markReadIfViewing(): void {
  const id = peer.value?.id;
  if (id && isActivelyViewing(id)) markConversationRead(id);
}

function touchContact(incoming: ChatMessage, readCurrent = false): void {
  const conversationId = incoming.conversationId;
  const isCurrent = peer.value?.id === conversationId;
  const contact = contacts.value.find((item) => item.id === conversationId);
  const own = incoming.mine || incoming.fromId === me.value;
  // 只有窗口在最前且正在看当前会话时才清零，最小化/被遮挡时正常累计未读
  const unread = own || (isCurrent && readCurrent) ? 0 : (contact?.unread ?? 0) + 1;

  const found = patchContact(conversationId, { lastMessage: incoming, unread });

  if (!found) {
    void ensureContactLoaded(conversationId, incoming, unread);
  } else if (contactsScrollTop <= 8 && !contactsLoading.value) {
    // 在顶部时直接按本地数据重排，不重新请求
    reorderContactsSoon();
  } else {
    pendingContactReorder.value = true;
  }

  if (!own) void refreshTotalUnread();
}

function removeConversationLocal(removed: Set<string>): void {
  if (removed.size === 0) return;
  const before = contacts.value.length;
  contacts.value = contacts.value.filter((contact) => !removed.has(contact.id));
  if (selectedContactIds.value.some((id) => removed.has(id))) {
    selectedContactIds.value = selectedContactIds.value.filter((id) => !removed.has(id));
  }
  if (peer.value && removed.has(peer.value.id)) {
    peer.value = null;
    messages.value = [];
    hasMore.value = false;
    hasNewer.value = false;
    groupInfoOpen.value = false;
    addMemberOpen.value = false;
    groupDetail.value = null;
  }
  if (profileContact.value && removed.has(profileContact.value.id)) {
    profileContact.value = null;
    profileOpen.value = false;
  }
  contactsTotal.value = Math.max(0, contactsTotal.value - (before - contacts.value.length));
}

async function refreshGroupMessageNames(id: string): Promise<void> {
  if (peer.value?.id !== id || peer.value.type !== 'group') return;
  try {
    const detail = await chatApi.groupDetail(id);
    if (peer.value?.id !== id) return;
    if (groupInfoOpen.value || groupDetail.value?.conversation.id === id) {
      groupDetail.value = detail;
    }
    const names = new Map(detail.members.map((member) => [member.userId, member.displayName]));
    if (names.size === 0) return;
    const rename = (msg: ChatMessage): ChatMessage => {
      const name = msg.fromId ? names.get(msg.fromId) : '';
      return name && name !== msg.fromName ? { ...msg, fromName: name } : msg;
    };
    messages.value = messages.value.map(rename);
    searchResults.value = searchResults.value.map(rename);
    const last = peer.value.lastMessage;
    const lastName = last?.fromId ? names.get(last.fromId) : '';
    if (last && lastName && lastName !== last.fromName) {
      patchContact(id, { lastMessage: { ...last, fromName: lastName } });
    }
  } catch {
    // 群可能已解散 / 自己被移出，忽略即可
  }
}

async function refreshConversation(id: string): Promise<void> {
  try {
    const fresh = await chatApi.conversation(id);
    const existing =
      contacts.value.find((contact) => contact.id === id) ??
      (peer.value?.id === id ? peer.value : null);
    const merged = { ...fresh, draft: existing?.draft || fresh.draft };
    if (!patchContact(id, merged)) {
      if (!contactQuery.value) {
        contacts.value = [...contacts.value, merged];
        contactsTotal.value += 1;
        reorderContactsSoon();
      }
    }
    if (groupInfoOpen.value && peer.value?.id === id) void loadGroupDetail();
  } catch {
    // 会话可能已被解散 / 移出
  }
}

async function handleFriendEvent(data: {
  kind?: string;
  request?: { user: ChatUser };
  friend?: ChatUser;
  conversation?: ChatConversation;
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
      contacts.value = contacts.value.map((contact) =>
        contact.type === 'direct' && contact.peerId === id ? { ...contact, online } : contact,
      );
      if (peer.value?.type === 'direct' && peer.value.peerId === id) {
        peer.value = { ...peer.value, online };
      }
      if (profileContact.value?.type === 'direct' && profileContact.value.peerId === id) {
        profileContact.value = { ...profileContact.value, online };
      }
      if (groupDetail.value) {
        groupDetail.value = {
          ...groupDetail.value,
          members: groupDetail.value.members.map((member) =>
            member.userId === id ? { ...member, online } : member,
          ),
        };
      }
      break;
    }
    case 'friend-remark': {
      const id = data.friendId;
      if (!id) break;
      const remark = typeof data.remark === 'string' ? data.remark : '';
      contacts.value = contacts.value.map((contact) =>
        contact.type === 'direct' && contact.peerId === id ? applyRemark(contact, remark) : contact,
      );
      if (peer.value?.type === 'direct' && peer.value.peerId === id) {
        peer.value = applyRemark(peer.value, remark);
      }
      if (profileContact.value?.type === 'direct' && profileContact.value.peerId === id) {
        profileContact.value = applyRemark(profileContact.value, remark);
      }
      break;
    }
    case 'friend-muted': {
      const ids = data.friendIds?.length ? data.friendIds : data.friendId ? [data.friendId] : [];
      if (ids.length === 0) break;
      const muted = data.muted === true;
      const affected = new Set(ids);
      contacts.value = contacts.value.map((contact) =>
        contact.type === 'direct' && contact.peerId && affected.has(contact.peerId)
          ? { ...contact, muted }
          : contact,
      );
      if (peer.value?.type === 'direct' && peer.value.peerId && affected.has(peer.value.peerId)) {
        peer.value = { ...peer.value, muted };
      }
      if (
        profileContact.value?.type === 'direct' &&
        profileContact.value.peerId &&
        affected.has(profileContact.value.peerId)
      ) {
        profileContact.value = { ...profileContact.value, muted };
      }
      break;
    }
    case 'friend-request':
      await loadRequestCount();
      break;
    case 'friend-accepted':
      // 服务端已经推送了完整好友信息和单聊会话，本地插入即可，不重拉分页列表
      if (data.conversation) upsertConversation(data.conversation);
      else if (data.friend) upsertContact(data.friend);
      await loadRequestCount();
      break;
    case 'friend-request-rejected':
    case 'friend-request-cancelled':
      await loadRequestCount();
      break;
    case 'friend-removed': {
      const ids = data.friendIds?.length ? data.friendIds : data.friendId ? [data.friendId] : [];
      if (ids.length === 0) break;
      const affected = new Set(ids);
      const removedConversations = new Set(
        contacts.value
          .filter(
            (contact) =>
              contact.type === 'direct' && contact.peerId && affected.has(contact.peerId),
          )
          .map((contact) => contact.id),
      );
      removeConversationLocal(removedConversations);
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
      conversation?: ChatConversation;
      friendId?: string;
      friendIds?: string[];
      userId?: string;
      online?: boolean;
      remark?: string;
      muted?: boolean;
      pinned?: boolean;
      conversationId?: string;
      conversationIds?: string[];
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
      messages?: ChatMessage[];
      unread?: number;
      clearedAt?: number;
      clearedId?: string;
    };

    if (data.kind === 'user-profile' && data.user) {
      const user = data.user;
      const matches = (contact: ChatContact) =>
        contact.type === 'direct' && contact.peerId === user.id;
      contacts.value = contacts.value.map((contact) => {
        if (!matches(contact)) return contact;
        if (contact.self) return { ...contact, avatar: user.avatar };
        return {
          ...contact,
          username: user.username,
          nickname: user.displayName,
          displayName: contact.remark || contact.groupNickname || user.displayName,
          avatar: user.avatar,
        };
      });
      if (peer.value && matches(peer.value)) {
        peer.value = peer.value.self
          ? { ...peer.value, avatar: user.avatar }
          : {
              ...peer.value,
              username: user.username,
              nickname: user.displayName,
              displayName: peer.value.remark || peer.value.groupNickname || user.displayName,
              avatar: user.avatar,
            };
      }
      if (profileContact.value && matches(profileContact.value)) {
        profileContact.value = profileContact.value.self
          ? { ...profileContact.value, avatar: user.avatar }
          : {
              ...profileContact.value,
              username: user.username,
              nickname: user.displayName,
              displayName:
                profileContact.value.remark ||
                profileContact.value.groupNickname ||
                user.displayName,
              avatar: user.avatar,
            };
      }
      if (groupDetail.value) {
        groupDetail.value = {
          ...groupDetail.value,
          members: groupDetail.value.members.map((member) =>
            member.userId === user.id
              ? {
                  ...member,
                  username: user.username,
                  displayName:
                    findDirectContact(user.id)?.remark || member.nickname || user.displayName,
                  avatar: user.avatar,
                }
              : member,
          ),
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
      if (data.conversationId) read.add(data.conversationId);
      for (const id of data.conversationIds ?? []) read.add(id);
      for (const pid of [data.peerId, ...(data.peerIds ?? [])].filter((id): id is string =>
        Boolean(id),
      )) {
        for (const contact of contacts.value) {
          if (contact.type === 'direct' && contact.peerId === pid) read.add(contact.id);
        }
      }
      contacts.value = contacts.value.map((contact) =>
        read.has(contact.id) ? { ...contact, unread: 0 } : contact,
      );
      if (peer.value && read.has(peer.value.id)) peer.value = { ...peer.value, unread: 0 };
      void refreshTotalUnread();
      return;
    }

    if (data.kind === 'conversation-pinned') {
      const ids = new Set<string>();
      if (data.conversationId) ids.add(data.conversationId);
      for (const id of data.conversationIds ?? []) ids.add(id);
      if (ids.size === 0) return;
      const pinned = data.pinned === true;
      contacts.value = contacts.value.map((contact) =>
        ids.has(contact.id) ? { ...contact, pinned } : contact,
      );
      if (peer.value && ids.has(peer.value.id)) peer.value = { ...peer.value, pinned };
      if (profileContact.value && ids.has(profileContact.value.id)) {
        profileContact.value = { ...profileContact.value, pinned };
      }
      if (contactsScrollTop <= 8 && !contactsLoading.value) reorderContactsSoon();
      else pendingContactReorder.value = true;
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
      const updates = data.messages ?? [];
      const updatedUnread = typeof data.unread === 'number' ? data.unread : undefined;
      if (updates.length > 0) {
        if (data.conversationId) {
          applyMessageUpdates(data.conversationId, updates, updatedUnread);
        } else {
          const byId = new Map(updates.map((msg) => [msg.id, msg]));
          messages.value = messages.value.map((msg) => byId.get(msg.id) ?? msg);
          searchResults.value = searchResults.value.map((msg) => byId.get(msg.id) ?? msg);
        }
      } else if (data.conversationId && updatedUnread !== undefined) {
        patchContact(data.conversationId, { unread: updatedUnread });
      }
      if (!data.conversationId || data.conversationId === peer.value?.id) {
        const updated = new Set([
          ...(data.ids ?? []),
          ...updates.map((msg) => msg.id),
        ]);
        selectedIds.value = selectedIds.value.filter((id) => !updated.has(id));
      }
      void refreshTotalUnread();
      return;
    }

    if (data.kind === 'messages-deleted') {
      const id = data.conversationId;
      if (!id) return;
      applyDeletedState(id, data.ids ?? [], data.messages ?? [], data.conversation ?? null);
      return;
    }

    if (data.kind === 'conversation-cleared') {
      const id = data.conversationId;
      if (id) {
        if (typeof data.clearedAt === 'number' && typeof data.clearedId === 'string') {
          applyClearedState(id, data.clearedAt, data.clearedId);
        } else {
          if (peer.value?.id === id) void reloadLatest();
          applyClearPreview(id, true);
          void refreshTotalUnread();
        }
      }
      return;
    }

    if (data.kind === 'conversation-removed') {
      const removed = new Set<string>();
      if (data.conversationId) removed.add(data.conversationId);
      for (const id of data.conversationIds ?? []) removed.add(id);
      const peerIds = new Set(
        [data.peerId, ...(data.peerIds ?? [])].filter((id): id is string => Boolean(id)),
      );
      if (peerIds.size > 0) {
        for (const contact of contacts.value) {
          if (contact.type === 'direct' && contact.peerId && peerIds.has(contact.peerId)) {
            removed.add(contact.id);
          }
        }
      }
      removeConversationLocal(removed);
      void refreshTotalUnread();
      return;
    }

    if (data.kind === 'group-updated' || data.kind === 'group-members-changed') {
      if (data.conversationId) {
        void refreshConversation(data.conversationId);
        if (peer.value?.id === data.conversationId) {
          void refreshGroupMessageNames(data.conversationId);
        }
      }
      return;
    }

    if (data.kind === 'group-removed') {
      const id = data.conversationId;
      if (!id) return;
      if (peer.value?.id === id) message.info('你已不在该群聊中');
      removeConversationLocal(new Set([id]));
      void refreshTotalUnread();
      return;
    }

    if (data.kind === 'group-muted') {
      if (data.conversationId) {
        patchContact(data.conversationId, { muted: data.muted === true });
      }
      return;
    }

    if (data.kind) {
      void handleFriendEvent(data);
      return;
    }

    const incoming = data.message;
    if (!incoming) return;

    const isCurrent = peer.value?.id === incoming.conversationId;
    const viewing = isActivelyViewing(incoming.conversationId);
    touchContact(incoming, viewing);

    if (isCurrent) {
      void appendMessage(incoming);
      if (!incoming.mine && viewing) markConversationRead(incoming.conversationId);
    }
  },
);

function onComposerEnter(event: KeyboardEvent): void {
  if (event.isComposing) return;
  event.preventDefault();
  void sendText();
}

function onComposerEsc(event: KeyboardEvent): void {
  if (event.isComposing) return;
  if (replyTarget.value) {
    event.preventDefault();
    cancelReply();
  }
}

async function sendText(): Promise<void> {
  const target = peer.value;
  const text = draft.value.trim();
  if (!target || sending.value) return;
  // 空内容点发送：清掉空白字符，把被撑高的输入框收回去
  if (!text) {
    clearComposer({ keepReply: true });
    return;
  }

  const replyId = replyTarget.value?.id;
  sending.value = true;
  try {
    const sent = await chatApi.send({
      id: generateUlid(),
      conversationId: target.id,
      type: 'text',
      text,
      ...(replyId ? { replyToId: replyId } : {}),
    });
    void appendMessage(sent);
    touchContact(sent);

    if (draftTimer) {
      clearTimeout(draftTimer);
      draftTimer = null;
    }
    pendingDraft = null;
    applyingDraft = true;
    draft.value = '';
    if (replyId && replyTarget.value?.id === replyId) replyTarget.value = null;
    setContactDraft(target.id, '');
    emojiOpen.value = false;
    void nextTick(autoResizeInput);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    sending.value = false;
  }
}

function clearComposer(options: { keepReply?: boolean } = {}): void {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
  if (draft.value) {
    applyingDraft = true;
    draft.value = '';
  }
  if (!options.keepReply) replyTarget.value = null;
  if (peer.value) {
    setContactDraft(peer.value.id, '');
    // 清空也要同步到服务器，否则下次进入会话时旧草稿会重新出现
    pendingDraft = { conversationId: peer.value.id, content: '' };
    void persistDraft();
  } else {
    pendingDraft = null;
  }
  void nextTick(() => {
    autoResizeInput();
    composerInput.value?.focus();
  });
}

function sendAttachment(kind: 'image' | 'file' | 'voice', file: File, duration = 0): void {
  const target = peer.value;
  if (!target) return;
  const replyId = replyTarget.value?.id;
  const clearReplyIfMatches = () => {
    if (replyId && replyTarget.value?.id === replyId) replyTarget.value = null;
  };

  uploads.enqueue({
    target: 'chat',
    file,
    meta: {
      kind,
      conversationId: target.id,
      duration,
      ...(replyId ? { replyToId: replyId } : {}),
    },
    onSuccess: (result) => {
      const sent = (result as ChatUploadResult).message;
      if (!sent) return;
      if (peer.value?.id === target.id) void appendMessage(sent);
      touchContact(sent);
      clearReplyIfMatches();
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
  const user = profileUser.value;
  const src = avatarOriginal(user?.avatar);
  if (!user || !src || !showAvatar(user.avatar)) return;
  avatarViewerImages.value = [
    {
      src,
      name: `${user.displayName || '用户'}的头像`,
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

/* ----------------------------- 文件卡片 ----------------------------- */

const FILE_KIND_BY_EXT: Record<string, string> = (() => {
  const groups: Record<string, string[]> = {
    pdf: ['pdf'],
    doc: ['doc', 'docx', 'rtf', 'odt', 'pages', 'wps'],
    sheet: ['xls', 'xlsx', 'csv', 'ods', 'numbers', 'et'],
    slide: ['ppt', 'pptx', 'odp', 'key', 'dps'],
    archive: ['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'zst'],
    audio: ['mp3', 'wav', 'flac', 'aac', 'm4a', 'ogg', 'opus', 'wma'],
    video: ['mp4', 'm4v', 'webm', 'ogv', 'mov', 'mkv', 'avi', 'wmv', 'flv'],
    image: ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'svg', 'heic', 'avif', 'tif', 'tiff'],
    code: [
      'js',
      'mjs',
      'cjs',
      'ts',
      'tsx',
      'jsx',
      'vue',
      'py',
      'go',
      'rs',
      'java',
      'kt',
      'c',
      'h',
      'cpp',
      'hpp',
      'cs',
      'php',
      'rb',
      'swift',
      'css',
      'scss',
      'less',
      'html',
      'htm',
      'json',
      'yml',
      'yaml',
      'toml',
      'xml',
      'sh',
      'bash',
      'sql',
      'md',
    ],
  };
  const map: Record<string, string> = {};
  for (const [kind, extensions] of Object.entries(groups)) {
    for (const extension of extensions) map[extension] = kind;
  }
  return map;
})();

const FILE_KIND_LABEL: Record<string, string> = {
  pdf: 'PDF 文档',
  doc: 'Word 文档',
  sheet: '表格',
  slide: '演示文稿',
  archive: '压缩包',
  audio: '音频',
  video: '视频',
  image: '图片',
  code: '代码',
  file: '文件',
};

function fileExtension(name: string): string {
  const base = (name || '').split(/[?#]/)[0] ?? '';
  const dot = base.lastIndexOf('.');
  if (dot <= 0 || dot === base.length - 1) return '';
  return base.slice(dot + 1).toLowerCase();
}

function fileKind(name: string): string {
  return FILE_KIND_BY_EXT[fileExtension(name)] ?? 'file';
}

function fileExtLabel(name: string): string {
  const extension = fileExtension(name);
  return extension ? extension.slice(0, 4).toUpperCase() : '';
}

function fileKindLabel(name: string): string {
  return FILE_KIND_LABEL[fileKind(name)] ?? '文件';
}

/* ------------------------------- 展示 ------------------------------- */

function pad2(value: number): string {
  return String(value).padStart(2, '0');
}

/** 气泡内只显示当天的时刻：HH:mm */
function formatClock(ms: number): string {
  const date = new Date(ms);
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

/** Telegram 风格的日期分隔：今天 / 昨天 / M月D日（跨年时带上年份） */
function formatDayLabel(ms: number): string {
  const date = new Date(ms);
  const now = new Date();
  const startOfDay = (value: Date): number =>
    new Date(value.getFullYear(), value.getMonth(), value.getDate()).getTime();
  const dayDiff = Math.round((startOfDay(now) - startOfDay(date)) / (24 * 60 * 60 * 1000));
  if (dayDiff === 0) return '今天';
  if (dayDiff === 1) return '昨天';
  const monthDay = `${date.getMonth() + 1}月${date.getDate()}日`;
  return date.getFullYear() === now.getFullYear() ? monthDay : `${date.getFullYear()}年${monthDay}`;
}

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

function dayKey(ms: number): string {
  const date = new Date(ms);
  return `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`;
}

/** 只在跨自然日（以及第一条消息）时插入日期分隔符 */
function showDaySeparator(index: number): boolean {
  if (index === 0) return true;
  const current = messages.value[index];
  const previous = messages.value[index - 1];
  return !current || !previous || dayKey(current.createdAt) !== dayKey(previous.createdAt);
}

function initial(name: string): string {
  return (name.trim()[0] ?? '?').toUpperCase();
}

function avatarColor(id: string): string {
  const palette = ['#22d3ee', '#6366f1', '#34d399', '#fbbf24', '#fb7185', '#a78bfa'];
  const index = [...id].reduce((sum, char) => sum + char.charCodeAt(0), 0) % palette.length;
  return palette[index] as string;
}

function messageSenderAvatar(msg: ChatMessage): string {
  if (isGroupChat.value) return msg.fromAvatar;
  return peer.value?.type === 'direct' ? peer.value.avatar : '';
}

function messageSenderName(msg: ChatMessage): string {
  if (isGroupChat.value) return msg.fromName || '成员';
  return peer.value?.displayName ?? '';
}

/** 头像地址存在且没有加载失败时才显示图片，否则回退到首字色块 */
function showAvatar(url: string | null | undefined): boolean {
  return Boolean(url) && !imageFailed(url);
}

function formatUnreadCount(count: number): string {
  return count > 99 ? '99+' : String(count);
}

function unreadTotal(): number {
  return totalUnread.value;
}

let disconnected = false;

function onVisibilityChange(): void {
  if (document.visibilityState === 'hidden') return;
  if (selectMode.value) {
    markReadIfViewing();
    return;
  }
  // 回到页面同步计数并标记当前会话已读；消息由实时连接推送，不打乱好友列表和滚动位置
  void Promise.all([loadRequestCount(), refreshTotalUnread()]).then(() => markReadIfViewing());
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
      void (async () => {
        await Promise.allSettled([refreshContactsInPlace(), loadRequestCount(), refreshTotalUnread()]);
        if (peer.value) await reloadLatest();
        markReadIfViewing();
      })();
    }
  },
);

// 同步“正在查看”状态给通知模块；切到前台/恢复窗口时把当前会话标为已读
watch(
  [() => peer.value?.id ?? '', chatWindowActive],
  ([id, active]) => {
    chatViewing.setActive(id, active);
    if (active && id && isActivelyViewing(id)) markConversationRead(id);
  },
  { immediate: true },
);

useEventListener(window, 'focus', markReadIfViewing);

onMounted(async () => {
  document.addEventListener('visibilitychange', onVisibilityChange);
  await Promise.all([loadContacts(), loadRequestCount(), refreshTotalUnread()]);
  await applyChatIntent();
  scrollToBottom();
  void nextTick(autoResizeInput);
});

onBeforeUnmount(() => {
  chatViewing.setActive('', false);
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
  revokeGroupCreatePreview();
  void persistDraft();
});
</script>

<template>
  <div
    ref="root"
    class="chat-app"
    :class="{ compact, 'is-action-menu-open': Boolean(actionMenuId) }"
  >
    <TopProgress :active="headerRefreshing" />
    <div v-if="contactsOpen" class="backdrop" @click="contactsOpen = false" />

    <aside class="sidebar h-sidebar" :class="{ open: contactsOpen }">
      <div class="side-head h-sidebar-head">
        <span v-if="unreadTotal() > 0" class="total-unread">{{
          formatUnreadCount(unreadTotal())
        }}</span>

        <span class="head-actions h-sidebar-actions">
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
            :title="selectMode ? '退出多选' : '多选会话'"
            @click="toggleSelectMode"
          >
            <IconListChecks />
          </button>
          <button class="head-btn" title="发起群聊" @click="openGroupCreate">
            <IconPlus />
          </button>
          <button class="head-btn" title="添加朋友" @click="openFriends('add')">
            <IconUserPlus />
            <i v-if="requestCount > 0" class="request-badge">
              {{ formatUnreadCount(requestCount) }}
            </i>
          </button>
        </span>
      </div>

      <div class="contact-search h-sidebar-search">
        <SearchInput
          v-model="contactFilter"
          placeholder="搜索会话"
          :busy="contactsLoading"
          :maxlength="64"
          @search="applyContactSearch"
        />
      </div>

      <SelectionBar
        v-if="selectMode"
        :count="selectedContactIds.length"
        :count-text="`已选 ${selectedContactIds.length} 个`"
        :all-selected="allContactsSelected"
        :select-all-disabled="selectableContactIds.length === 0"
        @toggle-all="toggleContactSelectAll"
        @clear="toggleSelectMode"
      >
        <NButton
          size="tiny"
          :disabled="selectedContactIds.length === 0 || batchBusy"
          @click="markSelectedRead"
        >
          标为已读
        </NButton>
        <NButton
          size="tiny"
          :disabled="selectedContactIds.length === 0 || batchBusy"
          @click="toggleSelectedPinned"
        >
          {{ selectedAllPinned ? '取消置顶' : '置顶' }}
        </NButton>
        <NButton
          size="tiny"
          :disabled="selectedContactIds.length === 0 || batchBusy"
          @click="toggleSelectedMuted"
        >
          {{ selectedAllMuted ? '取消勿扰' : '开启勿扰' }}
        </NButton>
      </SelectionBar>

      <div
        class="contacts"
        data-long-press-always
        :data-long-press-select="selectMode && selectedContactIds.length > 0 ? '' : undefined"
      >
        <button v-if="pendingContactReorder" class="reorder-hint" @click="jumpToLatestContacts">
          有新消息 ↑
        </button>

        <div class="contacts-viewport">
          <ListSkeleton v-if="contactsInitialLoading" variant="list" :count="6" />
          <CatEmpty
            v-else-if="contacts.length === 0 && contactQuery"
            size="xs"
            text="没有找到会话"
            hint="试试用户名、昵称、群名或备注"
          />
          <CatEmpty
            v-else-if="contacts.length === 0"
            size="xs"
            text="还没有会话"
            hint="点上方按钮添加朋友或发起群聊"
          />

          <NVirtualList
            v-else
            ref="contactsListRef"
            class="contacts-virtual h-vl-inset-x"
            :items="contacts"
            :item-size="contactItemSize"
            key-field="id"
            ignore-item-resize
            :padding-bottom="4 + contactsBottomInset"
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
                v-long-press="() => onContactLongPress(contact)"
                @click="onContactClick(contact, $event)"
              >
                <SelectionCheck
                  v-if="selectMode && isSelectableContact(contact)"
                  class="pick"
                  :checked="checkedContacts.has(contact.id)"
                  :label="`选择 ${contact.displayName}`"
                  @pick="onContactClick(contact, $event)"
                />

                <span
                  class="avatar"
                  :class="{
                    'h-avatar-transparent': showAvatar(contact.avatar),
                    'group-avatar': contact.type === 'group',
                  }"
                  :style="
                    showAvatar(contact.avatar) ? undefined : { background: avatarColor(contact.id) }
                  "
                  :title="
                    contact.type === 'group' ? '查看群聊信息' : contact.self ? '' : '查看好友信息'
                  "
                  @click.stop="openContactAvatar(contact)"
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
                    v-if="contact.type === 'direct'"
                    class="online"
                    :class="{
                      on: contact.self ? !selfStealth : contact.online,
                      stealth: contact.self && selfStealth,
                    }"
                  />
                </span>

                <span class="contact-main">
                  <span class="contact-top">
                    <MarqueeText class="contact-name" mode="hover" :speed="30">
                      <template
                        v-for="(part, partIndex) in highlightParts(contact.displayName)"
                        :key="partIndex"
                      >
                        <mark v-if="part.mark">{{ part.text }}</mark>
                        <template v-else>{{ part.text }}</template>
                      </template>
                    </MarqueeText>
                    <IconPin v-if="contact.pinned" class="pin-mark" title="已置顶" />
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
                    <MarqueeText
                      v-if="contact.draft"
                      class="contact-preview draft"
                      mode="hover"
                      :speed="30"
                      :text="`[草稿] ${contact.draft}`"
                    />
                    <MarqueeText
                      v-else
                      class="contact-preview"
                      mode="hover"
                      :speed="30"
                      :text="previewText(contact)"
                    />
                    <span v-if="contact.unread > 0" class="unread">{{
                      formatUnreadCount(contact.unread)
                    }}</span>
                  </span>
                </span>
              </button>
            </template>
          </NVirtualList>

          <BackToTop :container="contactsListContainer" offset-right="0.375rem" />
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
          <div
            class="head-main"
            :class="{ clickable: isGroupChat || (!peer.self && isDirectChat) }"
            @click="onHeadMainClick"
          >
            <MarqueeText class="head-name" mode="hover" :speed="30" :text="peer.displayName" />
            <span class="head-status">
              <template v-if="isGroupChat">
                {{ peer.memberCount }} 人<template v-if="peer.role === 'owner'">
                  · 我是群主</template
                ><template v-if="peer.muted"> · 勿扰</template>
              </template>
              <template v-else>
                {{ peer.self ? (selfStealth ? '隐身' : '在线') : peer.online ? '在线' : '离线'
                }}<template v-if="peer.muted && !peer.self"> · 勿扰</template>
              </template>
            </span>
          </div>
          <NButton
            v-if="isGroupChat"
            class="h-icon-btn"
            quaternary
            size="small"
            title="群聊信息"
            aria-label="群聊信息"
            @click="openGroupInfoFor(peer)"
          >
            <template #icon><IconInfo /></template>
          </NButton>
          <NButton
            class="h-icon-btn"
            v-if="isGroupChat"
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

        <div v-if="!searchMode" class="messages-wrap">
          <VirtualList
            ref="messagesListRef"
            class="messages"
            :data-long-press-select="selectionMode && selectedIds.length > 0 ? '' : undefined"
            padding-x="1rem"
            :items="messageListItems"
            :item-size="messageItemSize"
            item-resizable
            key-field="id"
            :padding-top="messagesInsetY"
            :padding-bottom="4 + messagesInsetY"
            :back-to-top="false"
            @scroll="onMessagesScroll"
          >
            <template #empty>
              <ListSkeleton v-if="messagesInitialLoading" variant="text" :count="6" />
              <CatEmpty
                v-else
                text="还没有消息"
                :hint="isGroupChat ? '发条消息，和群友打个招呼吧' : '打个招呼吧，猫帮你把话带到'"
              />
            </template>

            <template #default="{ item }">
              <div v-if="item.kind === 'time'" class="time-sep">
                {{ formatDayLabel(item.createdAt) }}
              </div>

              <div v-else-if="item.msg.type === 'system'" class="system-row">
                <span class="system-text">{{ item.msg.content }}</span>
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
                v-long-press="() => onMessageLongPress(item.msg)"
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
                  v-if="item.showSenderAvatar"
                  class="msg-avatar clickable"
                  :class="{
                    'h-avatar-transparent': showAvatar(messageSenderAvatar(item.msg)),
                  }"
                  :style="
                    showAvatar(messageSenderAvatar(item.msg))
                      ? undefined
                      : { background: avatarColor(item.msg.fromId || peer.id) }
                  "
                  role="button"
                  title="查看用户信息"
                  @click.stop="openUserProfile(item.msg.fromId)"
                >
                  <img
                    v-if="showAvatar(messageSenderAvatar(item.msg))"
                    :src="avatarThumb(messageSenderAvatar(item.msg))"
                    alt=""
                    width="32"
                    height="32"
                    loading="lazy"
                    decoding="async"
                    @error="markImageFailed(messageSenderAvatar(item.msg))"
                  />
                  <template v-else>{{ initial(messageSenderName(item.msg)) }}</template>
                </span>
                <span
                  v-else-if="isGroupChat && !item.msg.mine"
                  class="msg-avatar-placeholder"
                  aria-hidden="true"
                />

                <div class="msg-body">
                  <span v-if="isGroupChat && !item.msg.mine" class="msg-sender">
                    {{ item.msg.fromName }}
                  </span>
                  <div
                    class="bubble"
                    :class="{ self: item.msg.mine, media: item.msg.type !== 'text' }"
                  >
                    <button
                      v-if="item.msg.replyTo"
                      type="button"
                      class="reply-quote"
                      :class="{ disabled: !canJumpReply(item.msg.replyTo) }"
                      :disabled="!canJumpReply(item.msg.replyTo)"
                      @click.stop="jumpToReply(item.msg.replyTo)"
                    >
                      <span
                        class="reply-quote-name"
                        :style="{
                          color: avatarColor(item.msg.replyTo.fromId || item.msg.replyTo.id),
                        }"
                      >
                        {{ item.msg.replyTo.fromName || '某位成员' }}
                      </span>
                      <span class="reply-quote-text">{{
                        replyPreviewLabel(item.msg.replyTo)
                      }}</span>
                    </button>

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
                        <template v-else>{{ segment.text }}</template> </template
                      ><span class="msg-time">{{ formatClock(item.msg.createdAt) }}</span>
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
                      <span class="media-time">{{ formatClock(item.msg.createdAt) }}</span>
                    </div>

                    <button
                      v-else-if="item.msg.type === 'voice'"
                      class="voice"
                      @click="onMessageContentClick(item.msg, $event, () => playVoice(item.msg))"
                    >
                      <IconPlay v-if="playingVoice !== item.msg.id" class="voice-icon" />
                      <IconSquare v-else class="voice-icon" />
                      <span class="bars"
                        ><i
                          v-for="n in 12"
                          :key="n"
                          :style="{ height: `${30 + ((n * 37) % 70)}%` }"
                      /></span>
                      <span class="voice-duration">{{ item.msg.duration || 1 }}″</span>
                      <span class="msg-time voice-time">{{ formatClock(item.msg.createdAt) }}</span>
                    </button>

                    <a
                      v-else
                      class="file-card"
                      :href="chatFileUrl(item.msg)"
                      :download="item.msg.name"
                      @click.stop="onFileMessageClick(item.msg, $event)"
                    >
                      <span class="file-card-main">
                        <span class="file-card-icon">
                          <IconPlay v-if="isPlayableVideo(item.msg.name)" />
                          <template v-else-if="fileExtLabel(item.msg.name)">{{
                            fileExtLabel(item.msg.name)
                          }}</template>
                          <IconFile v-else />
                        </span>
                        <span class="file-card-info">
                          <span class="file-card-name">{{ item.msg.name || '文件' }}</span>
                          <span class="file-card-kind">{{ fileKindLabel(item.msg.name) }}</span>
                        </span>
                      </span>
                      <span class="file-card-foot">
                        <span class="file-card-size">{{
                          item.msg.size ? formatSize(item.msg.size) : '未知大小'
                        }}</span>
                        <span class="msg-time file-card-time">{{
                          formatClock(item.msg.createdAt)
                        }}</span>
                        <span class="file-card-download"><IconDownload /> 下载</span>
                      </span>
                    </a>
                  </div>
                </div>

                <span v-if="!selectionMode" class="msg-more-wrap">
                  <NDropdown
                    trigger="click"
                    size="small"
                    :show="actionMenuId === item.msg.id"
                    :options="messageOptions(item.msg)"
                    @update:show="(show) => setActionMenu(item.msg.id, show)"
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
              </div>
            </template>
          </VirtualList>

          <button
            v-if="!stickToBottom"
            type="button"
            class="new-message-jump"
            :class="{ 'has-unread': newMessageCount > 0 }"
            title="回到底部"
            :aria-label="jumpButtonLabel"
            @click="jumpToBottom"
          >
            <IconArrowDown class="new-message-jump-icon" aria-hidden="true" />
            <span v-if="newMessageCount > 0" class="new-message-jump-text">
              {{ formatUnreadCount(newMessageCount) }} 条新消息
            </span>
          </button>
        </div>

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
              {{ msg.mine ? '我' : isGroupChat ? msg.fromName || '系统' : peer.displayName }}
              · {{ formatTime(msg.createdAt) }}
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

        <SelectionBar
          v-if="selectionMode"
          :count="selectedIds.length"
          :count-text="`已选 ${selectedIds.length} 条`"
          :all-selected="allVisibleMessagesSelected"
          @toggle-all="toggleMessageSelectAll"
          @clear="toggleSelectionMode"
        >
          <NButton
            size="tiny"
            type="error"
            ghost
            :disabled="ownSelectedCount === 0"
            @click="isSelfChat ? deleteSelected() : recallSelected()"
          >
            {{ isSelfChat ? '删除' : '撤回' }}
          </NButton>
          <NButton size="tiny" :disabled="selectedIds.length === 0" @click="openForward">
            转发
          </NButton>
        </SelectionBar>

        <footer v-if="!selectionMode" class="composer">
          <div v-if="replyTarget" class="reply-bar">
            <div class="reply-bar-main">
              <span class="reply-bar-title">回复 {{ replyTarget.fromName || '某位成员' }}</span>
              <span class="reply-bar-text">{{ chatPreview(replyTarget) }}</span>
            </div>
            <NButton
              quaternary
              size="tiny"
              class="h-icon-btn"
              title="取消回复"
              aria-label="取消回复"
              @click="cancelReply"
            >
              <template #icon><IconX /></template>
            </NButton>
          </div>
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
              v-if="isDirectChat && !peer.self"
              class="h-icon-btn"
              quaternary
              size="small"
              title="抖一抖"
              aria-label="抖一抖"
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
            <div class="composer-field">
              <textarea
                ref="composerInput"
                v-model="draft"
                rows="2"
                placeholder="输入消息，Enter 发送，Shift+Enter 换行，可粘贴图片"
                @keydown.enter.exact="onComposerEnter"
                @keydown.esc="onComposerEsc"
                @paste="onPaste"
                @blur="flushDraft()"
              />
            </div>
            <NButton
              v-if="draft"
              quaternary
              size="tiny"
              class="composer-clear h-icon-btn"
              title="清空输入"
              aria-label="清空输入"
              @click="clearComposer()"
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
        <CatEmpty size="sm" text="还没有可以聊天的会话" hint="先加几个朋友，或者发起一个群聊">
          <div class="empty-actions">
            <button class="empty-action" @click="openFriends('add')">
              <IconUserPlus />
              添加朋友
            </button>
            <button class="empty-action secondary" @click="openGroupCreate">
              <IconUsers />
              发起群聊
            </button>
          </div>
        </CatEmpty>
      </div>
    </main>

    <FriendsDialog v-model:open="friendsOpen" :tab="friendsTab" @changed="onFriendsChanged" />
    <RemarkDialog v-model:open="remarkOpen" :contact="remarkTarget" @saved="saveRemark" />

    <FormDialog
      v-model:show="profileOpen"
      :title="profileTitle"
      width="sm"
      mask-closable
      close-on-esc
    >
      <p v-if="profileLoading" class="profile-hint">正在加载…</p>
      <template v-else-if="profileUser">
        <div class="friend-profile">
          <span
            class="profile-avatar"
            :class="{
              clickable: showAvatar(profileUser.avatar),
              'h-avatar-transparent': showAvatar(profileUser.avatar),
            }"
            :style="
              showAvatar(profileUser.avatar)
                ? undefined
                : { background: avatarColor(profileUser.id) }
            "
            :title="showAvatar(profileUser.avatar) ? '查看头像原图' : ''"
            @click="openAvatarPreview"
          >
            <img
              v-if="showAvatar(profileUser.avatar)"
              :src="avatarThumb(profileUser.avatar)"
              alt=""
              width="144"
              height="144"
              loading="lazy"
              decoding="async"
              @error="markImageFailed(profileUser.avatar)"
            />
            <template v-else>{{ initial(profileUser.displayName) }}</template>
          </span>
          <p class="profile-name">{{ profileUser.displayName }}</p>
          <p class="profile-username">@{{ profileUser.username }}</p>
          <p class="profile-meta">
            <template v-if="profileUser.self">这是你自己</template>
            <template v-else>
              {{ profileUser.online ? '在线' : '离线' }} · {{ profileRelationLabel }}
            </template>
          </p>
          <p v-if="profileContact?.remark" class="profile-meta">
            备注：{{ profileContact.remark }}
          </p>
        </div>

        <div v-if="!profileUser.self" class="profile-actions">
          <template v-if="profileContact">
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
          </template>

          <template v-else-if="profileUser.relation === 'friend'">
            <NButton size="small" @click="chatFromProfile">发消息</NButton>
            <NButton size="small" type="error" ghost @click="removeFriendFromProfile">
              删除好友
            </NButton>
          </template>

          <template v-else-if="profileUser.relation === 'pending_in'">
            <NButton
              size="small"
              type="primary"
              :loading="profileBusy"
              :disabled="profileBusy"
              @click="addFriendFromProfile"
            >
              同意好友申请
            </NButton>
            <NButton size="small" ghost :disabled="profileBusy" @click="rejectFriendFromProfile">
              拒绝
            </NButton>
          </template>

          <NButton v-else-if="profileUser.relation === 'pending_out'" size="small" disabled>
            已发送好友申请
          </NButton>

          <NButton
            v-else
            size="small"
            type="primary"
            :loading="profileBusy"
            :disabled="profileBusy"
            @click="addFriendFromProfile"
          >
            添加好友
          </NButton>
        </div>
      </template>
    </FormDialog>

    <FormDialog v-model:show="forwardOpen" title="转发消息" width="sm" mask-closable close-on-esc>
      <p class="forward-tip">选择要转发到哪个会话，已选 {{ selectedIds.length }} 条消息</p>
      <div class="forward-search">
        <SearchInput
          ref="forwardSearchInput"
          v-model="forwardFilter"
          placeholder="搜索会话"
          @search="applyForwardSearch"
        />
      </div>
      <div class="forward-body">
        <VirtualList
          ref="forwardListRef"
          padding-x="0.25rem"
          :items="forwardResults"
          :item-size="forwardItemSize"
          :has-more="Boolean(forwardNextCursor)"
          :loading-more="forwardLoadingMore"
          :padding-top="4"
          :padding-bottom="4"
          @load-more="loadForwardContacts(false)"
        >
          <template #default="{ item: contact }">
            <button
              :key="contact.id"
              type="button"
              class="forward-row"
              :class="{ active: forwardTargetId === contact.id }"
              @click="forwardTargetId = contact.id"
            >
              <span
                class="member-avatar small"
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
              <span v-if="contact.type === 'group'" class="forward-tag">群聊</span>
            </button>
          </template>
          <template #empty>
            <p v-if="forwardLoading" class="picker-hint">加载中…</p>
            <CatEmpty
              v-else
              size="xs"
              text="没有匹配的会话"
              hint="换个名字，或者先添加好友 / 发起群聊"
            />
          </template>
        </VirtualList>
      </div>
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

    <FormDialog
      v-model:show="groupCreateOpen"
      title="发起群聊"
      width="sm"
      mask-closable
      close-on-esc
    >
      <div class="group-form">
        <div class="group-avatar-row">
          <button
            type="button"
            class="group-avatar-picker"
            :class="{ 'has-image': Boolean(groupCreateAvatarPreview) }"
            title="选择群头像"
            @click="groupCreateAvatarInput?.click()"
          >
            <img v-if="groupCreateAvatarPreview" :src="groupCreateAvatarPreview" alt="" />
            <IconCamera v-else />
          </button>
          <div class="group-avatar-meta">
            <p class="group-avatar-label">群头像（可选）</p>
            <div class="group-avatar-actions">
              <NButton size="tiny" @click="groupCreateAvatarInput?.click()">
                {{ groupCreateAvatarPreview ? '更换头像' : '上传头像' }}
              </NButton>
              <NButton
                v-if="groupCreateAvatarPreview"
                size="tiny"
                quaternary
                @click="clearGroupCreateAvatar"
              >
                移除
              </NButton>
            </div>
          </div>
          <input
            ref="groupCreateAvatarInput"
            type="file"
            accept="image/*"
            hidden
            @change="onGroupCreateAvatarChange"
          />
        </div>

        <label class="field-label">群名称</label>
        <NInput
          v-model:value="groupCreateName"
          size="small"
          :maxlength="30"
          show-count
          placeholder="给群聊起个名字"
        />

        <label class="field-label">
          邀请成员（仅限好友）
          <span v-if="groupCreateMaxMembers" class="field-hint">
            已选 {{ groupCreateSelected.length }} 人 · 含群主最多 {{ groupCreateMaxMembers }} 人
          </span>
        </label>
        <div v-if="groupCreatePicked.length" class="picked-users">
          <button
            v-for="user in groupCreatePicked"
            :key="user.id"
            type="button"
            class="picked-user"
            :title="`移除 ${user.displayName}`"
            @click="removeGroupCreatePicked(user.id)"
          >
            {{ user.displayName }}
            <IconX />
          </button>
        </div>
        <SearchInput
          v-model="groupCreateKeyword"
          placeholder="搜索用户名或昵称"
          :busy="groupCreateLoading"
          :show-button="true"
          @search="applyGroupCreateSearch"
        />
        <div class="user-picker-body" data-long-press-always>
          <VirtualList
            ref="groupCreateListRef"
            padding-x="0.25rem"
            :items="groupCreateUsers"
            :item-size="groupPickerItemSize"
            :has-more="Boolean(groupCreateNextCursor)"
            :loading-more="groupCreateLoadingMore"
            :padding-top="pickerInsetY"
            :padding-bottom="4 + pickerInsetY"
            @load-more="loadGroupCreateUsers(false)"
          >
            <template #default="{ item: user }">
              <div
                :key="user.id"
                class="user-picker-row"
                :class="{ picked: groupCreateSelected.includes(user.id) }"
                v-long-press="() => onGroupCreateUserLongPress(user)"
                @click="onGroupCreateUserClick(user, $event)"
              >
                <SelectionCheck
                  :checked="groupCreateSelected.includes(user.id)"
                  :label="`选择 ${user.displayName}`"
                  @pick="onGroupCreateUserClick(user, $event)"
                />
                <span
                  class="member-avatar small"
                  :class="{ 'h-avatar-transparent': showAvatar(user.avatar) }"
                  :style="
                    showAvatar(user.avatar) ? undefined : { background: avatarColor(user.id) }
                  "
                >
                  <img
                    v-if="showAvatar(user.avatar)"
                    :src="avatarThumb(user.avatar)"
                    alt=""
                    loading="lazy"
                    decoding="async"
                    @error="markImageFailed(user.avatar)"
                  />
                  <template v-else>{{ initial(user.displayName) }}</template>
                  <i v-if="user.online" class="online on" />
                </span>
                <span class="user-picker-main">
                  <span class="user-picker-name">{{ user.displayName }}</span>
                  <span class="user-picker-username">@{{ user.username }}</span>
                </span>
              </div>
            </template>
            <template #empty>
              <p class="picker-hint">
                {{
                  groupCreateLoading
                    ? '搜索中…'
                    : groupCreateKeyword.trim()
                      ? '没有找到好友'
                      : '暂无可邀请的好友'
                }}
              </p>
            </template>
          </VirtualList>
        </div>
      </div>
      <template #footer>
        <FormActions
          submit-text="创建群聊"
          :loading="groupCreateBusy"
          :disabled="groupCreateBusy || !groupCreateName.trim()"
          @cancel="groupCreateOpen = false"
          @submit="submitGroupCreate"
        />
      </template>
    </FormDialog>

    <FormDialog v-model:show="groupInfoOpen" title="群聊信息" width="md" mask-closable close-on-esc>
      <p v-if="groupDetailLoading && !groupDetail" class="picker-hint">加载中…</p>
      <div v-else-if="groupDetail" class="group-info">
        <div class="group-info-head">
          <button
            type="button"
            class="profile-avatar group-info-avatar"
            :class="{
              editable: isGroupOwner,
              'h-avatar-transparent': showAvatar(groupDetail.conversation.avatar),
            }"
            :style="
              showAvatar(groupDetail.conversation.avatar)
                ? undefined
                : { background: avatarColor(groupDetail.conversation.id) }
            "
            :title="isGroupOwner ? '更换群头像' : ''"
            :disabled="!isGroupOwner || groupAvatarUploading"
            @click="isGroupOwner && groupAvatarInput?.click()"
          >
            <img
              v-if="showAvatar(groupDetail.conversation.avatar)"
              :src="avatarThumb(groupDetail.conversation.avatar)"
              alt=""
              width="72"
              height="72"
              loading="lazy"
              decoding="async"
              @error="markImageFailed(groupDetail.conversation.avatar)"
            />
            <template v-else>{{ initial(groupDetail.conversation.name || '群') }}</template>
            <span v-if="isGroupOwner" class="avatar-edit-badge">
              <IconCamera />
            </span>
          </button>
          <div class="group-info-title">
            <p class="profile-name">{{ groupDetail.conversation.name }}</p>
            <p class="profile-meta">
              {{ groupDetail.members.length }} 人<template v-if="isGroupOwner">
                · 我是群主</template
              >
            </p>
            <div v-if="isGroupOwner" class="group-avatar-actions">
              <NButton
                size="tiny"
                :loading="groupAvatarUploading"
                :disabled="groupAvatarUploading"
                @click="groupAvatarInput?.click()"
              >
                更换群头像
              </NButton>
              <NButton
                v-if="groupDetail.conversation.avatar"
                size="tiny"
                quaternary
                :disabled="groupAvatarUploading"
                @click="removeGroupAvatar"
              >
                移除
              </NButton>
            </div>
          </div>
          <input
            ref="groupAvatarInput"
            type="file"
            accept="image/*"
            hidden
            @change="onGroupAvatarChange"
          />
        </div>

        <div class="group-info-section">
          <label class="field-label">群名称</label>
          <NInput
            v-if="isGroupOwner"
            v-model:value="groupNameDraft"
            size="small"
            :maxlength="30"
            show-count
            placeholder="群名称"
          />
          <p v-else class="group-info-text">{{ groupDetail.conversation.name }}</p>
        </div>

        <div class="group-info-section">
          <label class="field-label">群公告</label>
          <NInput
            v-if="isGroupOwner"
            v-model:value="groupAnnouncementDraft"
            type="textarea"
            size="small"
            :maxlength="500"
            show-count
            :autosize="{ minRows: 2, maxRows: 5 }"
            placeholder="填写群公告（可选）"
          />
          <p v-else class="group-info-text announcement">
            {{ groupDetail.conversation.announcement || '暂无群公告' }}
          </p>
        </div>

        <div v-if="isGroupOwner" class="group-info-save">
          <NButton
            size="small"
            type="primary"
            :loading="groupEditBusy"
            :disabled="groupEditBusy"
            @click="saveGroupInfo"
          >
            保存资料
          </NButton>
        </div>

        <div class="group-members-head">
          <span>群成员 {{ groupDetail.members.length }}/{{ groupDetail.maxMembers }}</span>
          <NButton size="tiny" @click="openAddMember">
            <template #icon><IconUserPlus /></template>
            邀请成员
          </NButton>
        </div>
        <div class="member-list">
          <div v-for="member in groupDetail.members" :key="member.userId" class="member-row">
            <span
              class="member-avatar"
              :class="{
                clickable: member.userId !== me,
                'h-avatar-transparent': showAvatar(member.avatar),
              }"
              :style="
                showAvatar(member.avatar) ? undefined : { background: avatarColor(member.userId) }
              "
              @click.stop="member.userId !== me && openUserProfile(member.userId)"
            >
              <img
                v-if="showAvatar(member.avatar)"
                :src="avatarThumb(member.avatar)"
                alt=""
                loading="lazy"
                decoding="async"
                @error="markImageFailed(member.avatar)"
              />
              <template v-else>{{ initial(member.displayName) }}</template>
              <i v-if="member.online" class="online on" />
            </span>
            <div class="member-main">
              <span class="member-name">
                {{ member.displayName }}<template v-if="member.userId === me">（我）</template>
              </span>
              <span class="member-username">@{{ member.username }}</span>
            </div>
            <span v-if="member.role === 'owner'" class="role-badge">群主</span>
            <NButton
              v-if="canEditGroupNickname(member)"
              size="tiny"
              quaternary
              @click="openGroupNickname(member)"
            >
              改群昵称
            </NButton>
            <template v-if="isGroupOwner && member.userId !== me">
              <NButton size="tiny" quaternary @click="transferGroup(member)">转让</NButton>
              <NButton size="tiny" quaternary type="error" @click="removeGroupMember(member)">
                移出
              </NButton>
            </template>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="group-info-footer">
          <NButton v-if="isGroupOwner" size="small" type="error" ghost @click="dissolveGroup">
            <template #icon><IconTrash2 /></template>
            解散群聊
          </NButton>
          <NButton v-else size="small" type="error" ghost @click="leaveGroup">
            <template #icon><IconLogOut /></template>
            退出群聊
          </NButton>
          <NButton size="small" @click="groupInfoOpen = false">关闭</NButton>
        </div>
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="groupNicknameOpen"
      title="修改群昵称"
      width="sm"
      mask-closable
      close-on-esc
    >
      <p class="picker-hint">
        设置你在本群里的显示名称，留空则使用昵称；群主可以修改其他成员的群昵称。
      </p>
      <NInput
        v-model:value="groupNicknameValue"
        size="small"
        :maxlength="32"
        show-count
        placeholder="填写群昵称（最多 32 个字符）"
      />
      <template #footer>
        <FormActions
          submit-text="保存"
          :loading="groupNicknameBusy"
          :disabled="groupNicknameBusy"
          @cancel="groupNicknameOpen = false"
          @submit="submitGroupNickname"
        />
      </template>
    </FormDialog>

    <FormDialog v-model:show="addMemberOpen" title="邀请成员" width="sm" mask-closable close-on-esc>
      <p class="forward-tip">
        选择要邀请的好友加入群聊，已选 {{ addMemberSelected.length }} 人
        <template v-if="addMemberMaxMembers || groupDetail?.maxMembers">
          · 群成员上限 {{ addMemberMaxMembers || groupDetail?.maxMembers }} 人
        </template>
      </p>
      <div class="forward-search">
        <SearchInput
          v-model="addMemberKeyword"
          placeholder="搜索用户名或昵称"
          :busy="addMemberLoading"
          :show-button="true"
          @search="applyAddMemberSearch"
        />
      </div>
      <div v-if="addMemberPicked.length" class="picked-users">
        <button
          v-for="user in addMemberPicked"
          :key="user.id"
          type="button"
          class="picked-user"
          :title="`移除 ${user.displayName}`"
          @click="removeAddMemberPicked(user.id)"
        >
          {{ user.displayName }}
          <IconX />
        </button>
      </div>
      <div class="user-picker-body" data-long-press-always>
        <VirtualList
          ref="addMemberListRef"
          padding-x="0.25rem"
          :items="addMemberUsers"
          :item-size="groupPickerItemSize"
          :has-more="Boolean(addMemberNextCursor)"
          :loading-more="addMemberLoadingMore"
          :padding-top="pickerInsetY"
          :padding-bottom="4 + pickerInsetY"
          @load-more="loadAddMemberUsers(false)"
        >
          <template #default="{ item: user }">
            <div
              :key="user.id"
              class="user-picker-row"
              :class="{ picked: addMemberSelected.includes(user.id) }"
              v-long-press="() => onAddMemberUserLongPress(user)"
              @click="onAddMemberUserClick(user, $event)"
            >
              <SelectionCheck
                :checked="addMemberSelected.includes(user.id)"
                :label="`选择 ${user.displayName}`"
                @pick="onAddMemberUserClick(user, $event)"
              />
              <span
                class="member-avatar small"
                :class="{ 'h-avatar-transparent': showAvatar(user.avatar) }"
                :style="showAvatar(user.avatar) ? undefined : { background: avatarColor(user.id) }"
              >
                <img
                  v-if="showAvatar(user.avatar)"
                  :src="avatarThumb(user.avatar)"
                  alt=""
                  loading="lazy"
                  decoding="async"
                  @error="markImageFailed(user.avatar)"
                />
                <template v-else>{{ initial(user.displayName) }}</template>
                <i v-if="user.online" class="online on" />
              </span>
              <span class="user-picker-main">
                <span class="user-picker-name">{{ user.displayName }}</span>
                <span class="user-picker-username">@{{ user.username }}</span>
              </span>
            </div>
          </template>
          <template #empty>
            <p class="picker-hint">
              {{
                addMemberLoading
                  ? '搜索中…'
                  : addMemberKeyword.trim()
                    ? '没有找到好友'
                    : '没有可邀请的好友'
              }}
            </p>
          </template>
        </VirtualList>
      </div>
      <template #footer>
        <div class="forward-actions">
          <NButton size="small" @click="addMemberOpen = false">取消</NButton>
          <NButton
            size="small"
            type="primary"
            :loading="addMemberBusy"
            :disabled="addMemberBusy || addMemberSelected.length === 0"
            @click="submitAddMembers"
          >
            邀请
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

/*
 * 安卓 Chromium 的触摸目标校正（touch adjustment）会在触摸点附近挑选候选节点，
 * 菜单盖住 composer 时可能把菜单项的点击改派给下面的输入框/工具按钮，导致菜单被
 * clickoutside 关掉却没触发 select。菜单本身 Teleport 到 body，打开期间让聊天
 * 内容不参与触摸命中，点击菜单外仍由 clickoutside 正常关闭。
 */
.chat-app.is-action-menu-open > * {
  pointer-events: none;
}

.total-unread {
  flex-shrink: 0;
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: #fff;
  background: #f04438;
  border-radius: 999rem;
}

.head-btn {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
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

.head-btn.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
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

.contacts {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 横向与底部不留白，让虚拟列表滚动条贴到侧栏右侧和底部；内容留白由列表内边距提供 */
  padding: 0;
  overflow: hidden;
}

.contacts > :not(.contacts-viewport) {
  width: auto;
  margin-right: 0.375rem;
  margin-left: 0.375rem;
}

.contacts-viewport {
  position: relative;
  flex: 1;
  min-height: 0;
}

.contacts-viewport > :not(.h-vl-inset-x):not(.h-back-to-top) {
  width: auto;
  margin-right: 0.375rem;
  margin-bottom: 0.5rem;
  margin-left: 0.375rem;
}

.contacts-virtual {
  --h-vl-padding-x: 0.375rem;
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
  min-width: 0;
  font-size: 0.8125rem;
  color: var(--h-text-strong);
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

.pin-mark {
  flex-shrink: 0;
  width: 0.8125rem;
  height: 0.8125rem;
  color: var(--h-primary);
}

.muted-mark {
  flex-shrink: 0;
  width: 0.8125rem;
  height: 0.8125rem;
  color: var(--h-warning);
}

.contact-preview {
  flex: 1;
  min-width: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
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

.head-main.clickable {
  cursor: pointer;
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

.messages-wrap {
  position: relative;
  display: flex;
  flex: 1;
  min-width: 0;
  min-height: 0;
}

.messages {
  /* 不留白，让虚拟列表滚动条贴到聊天区上下和右侧边缘；内容留白由列表内边距提供 */
  flex: 1;
  min-width: 0;
  min-height: 0;
  padding: 0;
  overflow: hidden;
  background:
    radial-gradient(circle at 20% 0%, var(--h-primary-soft), transparent 45%), var(--h-surface);
}

.messages :deep(.h-virtual-list__empty) {
  padding-right: 1rem;
  padding-left: 1rem;
}

.new-message-jump {
  position: absolute;
  bottom: 0.75rem;
  left: 50%;
  z-index: 5;
  display: inline-flex;
  gap: 0.375rem;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  padding: 0;
  font-family: inherit;
  font-size: 0.75rem;
  font-weight: 500;
  line-height: 1;
  color: var(--h-text);
  white-space: nowrap;
  cursor: pointer;
  background: color-mix(in oklab, var(--h-surface) 86%, transparent);
  border: 1px solid var(--h-border-strong);
  border-radius: 999rem;
  box-shadow:
    0 0.125rem 0.5rem rgba(0, 0, 0, 0.12),
    0 0.5rem 1.25rem rgba(0, 0, 0, 0.16);
  backdrop-filter: blur(0.75rem);
  transform: translateX(-50%);
  transition:
    color 0.16s ease,
    background-color 0.16s ease,
    border-color 0.16s ease,
    box-shadow 0.16s ease,
    transform 0.16s ease;
}

.new-message-jump:hover {
  color: var(--h-primary);
  background: color-mix(in oklab, var(--h-surface) 94%, var(--h-primary) 6%);
  border-color: var(--h-primary-border);
  box-shadow:
    0 0.25rem 0.75rem color-mix(in oklab, var(--h-primary) 18%, transparent),
    0 0.5rem 1.25rem rgba(0, 0, 0, 0.14);
  transform: translate(-50%, -0.125rem);
}

.new-message-jump:active {
  transform: translate(-50%, 0);
}

.new-message-jump:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 2px;
}

.new-message-jump.has-unread {
  width: auto;
  padding: 0 0.75rem 0 0.625rem;
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-color: transparent;
  box-shadow:
    0 0.125rem 0.375rem color-mix(in oklab, var(--h-primary) 24%, transparent),
    0 0.5rem 1.125rem color-mix(in oklab, var(--h-primary) 22%, rgba(0, 0, 0, 0.24));
}

.new-message-jump.has-unread:hover {
  color: var(--h-on-primary);
  background: var(--h-primary-hover);
  border-color: transparent;
  box-shadow:
    0 0.25rem 0.625rem color-mix(in oklab, var(--h-primary) 28%, transparent),
    0 0.5rem 1rem color-mix(in oklab, var(--h-primary) 26%, rgba(0, 0, 0, 0.26));
}

.new-message-jump.has-unread:active {
  background: var(--h-primary-pressed);
}

.new-message-jump-icon {
  flex: 0 0 auto;
  width: 0.9375rem;
  height: 0.9375rem;
  font-size: 0.9375rem;
  transition: transform 0.16s ease;
}

.new-message-jump:hover .new-message-jump-icon {
  transform: translateY(0.0625rem);
}

.new-message-jump-text {
  line-height: 1;
}

@media (pointer: coarse) {
  .new-message-jump {
    width: 2.25rem;
    height: 2.25rem;
  }

  .new-message-jump.has-unread {
    width: auto;
    padding: 0 0.875rem 0 0.75rem;
  }

  .new-message-jump-icon {
    width: 1rem;
    height: 1rem;
    font-size: 1rem;
  }
}

@media (prefers-reduced-motion: reduce) {
  .new-message-jump,
  .new-message-jump-icon {
    transition: none;
  }

  .new-message-jump:hover {
    transform: translateX(-50%);
  }

  .new-message-jump:hover .new-message-jump-icon {
    transform: none;
  }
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
  height: 12rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.forward-body :deep(.cat-empty) {
  flex: 1;
}

.forward-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  box-sizing: border-box;
  width: 100%;
  height: 2.5rem;
  padding: 0 0.375rem;
  font: inherit;
  color: inherit;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.forward-row:hover {
  background: var(--h-hover);
}

.forward-row.active {
  background: var(--h-primary-soft);
}

.forward-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-strong);
  text-align: left;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.forward-tag {
  flex-shrink: 0;
  padding: 0.0625rem 0.3125rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.forward-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

.time-sep {
  width: fit-content;
  margin: 0.75rem auto 0.5rem;
  padding: 0.1875rem 0.625rem;
  font-size: 0.625rem;
  font-weight: 600;
  line-height: 1.4;
  color: var(--h-text-dim);
  text-align: center;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999px;
}

.system-row {
  display: flex;
  justify-content: center;
  margin: 0.5rem 0 0.625rem;
}

.system-text {
  display: inline-block;
  max-width: 85%;
  padding: 0.125rem 0.5rem;
  font-size: 0.625rem;
  line-height: 1.5;
  color: var(--h-text-dim);
  text-align: center;
  word-break: break-word;
  background: var(--h-surface-2);
  border-radius: 999rem;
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

.msg-avatar-placeholder {
  flex-shrink: 0;
  width: 2rem;
}

.msg-body {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  max-width: min(70%, 34rem);
}

.msg-sender {
  max-width: 100%;
  overflow: hidden;
  padding-left: 0.125rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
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
  border: 0;
  border-radius: 1rem 1rem 1rem 0.25rem;
}

.bubble.self {
  color: var(--h-text-strong);
  background: color-mix(in oklab, var(--h-primary) 20%, var(--h-surface));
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

.reply-quote {
  display: flex;
  flex-direction: column;
  gap: 0.0625rem;
  box-sizing: border-box;
  width: 100%;
  margin: 0 0 0.375rem;
  padding: 0.1875rem 0.5rem;
  font: inherit;
  color: inherit;
  text-align: left;
  cursor: pointer;
  background: color-mix(in oklab, var(--h-primary) 10%, transparent);
  border: 0;
  border-left: 0.1875rem solid var(--h-primary);
  border-radius: 0.375rem;
}

.reply-quote.disabled {
  cursor: default;
  opacity: 0.72;
}

.reply-quote-name {
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  line-height: 1.35;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.reply-quote-text {
  overflow: hidden;
  font-size: 0.75rem;
  line-height: 1.35;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.bubble.self .reply-quote {
  background: color-mix(in oklab, var(--h-primary) 14%, transparent);
}

.bubble.media .reply-quote {
  margin-bottom: 0.25rem;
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

/* Telegram 风格：每条消息自己的时刻，文字消息贴在最后一行右侧，放不下时自动换行 */
.msg-time {
  font-size: 0.5625rem;
  font-variant-numeric: tabular-nums;
  line-height: 1.2;
  color: inherit;
  white-space: nowrap;
  pointer-events: none;
  user-select: none;
  opacity: 0.55;
}

.bubble .text .msg-time {
  float: right;
  margin: 0.25rem 0 0 0.5rem;
}

.voice .msg-time {
  flex-shrink: 0;
  margin-left: 0.125rem;
}

.file-card-foot .msg-time {
  flex-shrink: 0;
  opacity: 1;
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
  top: 0.375rem;
  right: 0.375rem;
  padding: 0.125rem 0.375rem;
  font-size: 0.5625rem;
  line-height: 1.2;
  color: #fff;
  pointer-events: none;
  background: rgba(0, 0, 0, 0.55);
  border-radius: 999px;
}

.media-time {
  position: absolute;
  right: 0.375rem;
  bottom: 0.375rem;
  padding: 0.125rem 0.375rem;
  font-size: 0.5625rem;
  font-variant-numeric: tabular-nums;
  line-height: 1.2;
  color: #fff;
  pointer-events: none;
  background: rgba(0, 0, 0, 0.55);
  border-radius: 999px;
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

/* 文件消息：保持气泡外观，内部用卡片式排布和语音区分 */
.file-card {
  display: flex;
  flex-direction: column;
  width: 15rem;
  max-width: min(15rem, 64vw);
  color: inherit;
  text-decoration: none;
  cursor: pointer;
}

.file-card-main {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.4375rem 0.5rem;
}

.file-card-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  font-size: 0.5625rem;
  font-weight: 700;
  letter-spacing: 0.02em;
  color: var(--h-primary);
  background: color-mix(in oklab, var(--h-primary) 16%, transparent);
  border-radius: 0.5rem;
  transition: background 0.15s ease;
}

.file-card:hover .file-card-icon {
  background: color-mix(in oklab, var(--h-primary) 26%, transparent);
}

.file-card-icon svg {
  width: 1.125rem;
  height: 1.125rem;
}

.file-card-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.file-card-name {
  display: -webkit-box;
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  line-height: 1.35;
  color: inherit;
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}

.file-card-kind {
  overflow: hidden;
  font-size: 0.625rem;
  line-height: 1.2;
  opacity: 0.65;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.file-card-foot {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.3125rem 0.5rem;
  font-size: 0.625rem;
  opacity: 0.75;
  border-top: 1px solid color-mix(in oklab, currentcolor 14%, transparent);
}

.file-card-size {
  flex-shrink: 0;
}

.file-card-download {
  display: inline-flex;
  gap: 0.1875rem;
  align-items: center;
  font-weight: 600;
  color: var(--h-primary);
}

.file-card-download svg {
  width: 0.6875rem;
  height: 0.6875rem;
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

.reply-bar {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin-bottom: 0.375rem;
  padding: 0.25rem 0.375rem 0.25rem 0.5rem;
  background: var(--h-surface-2);
  border-left: 0.1875rem solid var(--h-primary);
  border-radius: 0.375rem;
}

.reply-bar-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.0625rem;
  min-width: 0;
}

.reply-bar-title {
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  line-height: 1.35;
  color: var(--h-primary);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.reply-bar-text {
  overflow: hidden;
  font-size: 0.75rem;
  line-height: 1.35;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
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

.composer-field {
  display: flex;
  flex: 1;
  min-width: 0;
  max-height: 12.5rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.composer-field:focus-within {
  border-color: var(--h-primary-border);
}

textarea {
  display: block;
  flex: 1;
  width: 100%;
  min-width: 0;
  min-height: calc(2.5rem - 2px);
  max-height: calc(12.5rem - 2px);
  padding: 0.4375rem 0.625rem;
  font-family: inherit;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: var(--h-text);
  resize: none;
  scrollbar-gutter: stable;
  background: transparent;
  border: 0;
  border-radius: 0;
  outline: none;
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

.group-form {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.field-hint {
  margin-left: 0.375rem;
  font-size: 0.75rem;
  font-weight: 400;
  color: var(--h-text-dim);
}

.field-label {
  display: block;
  margin: 0.5rem 0 0.25rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
}

.group-avatar-row {
  display: flex;
  gap: 0.75rem;
  align-items: center;
  margin-bottom: 0.25rem;
}

.group-avatar-picker {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 3.5rem;
  height: 3.5rem;
  overflow: hidden;
  font-size: 1.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px dashed var(--h-border-strong);
  border-radius: 1rem;
}

.group-avatar-picker:hover {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
}

.group-avatar-picker.has-image {
  border-style: solid;
  border-color: var(--h-border);
}

.group-avatar-picker img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.group-avatar-meta {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  min-width: 0;
}

.group-avatar-label {
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.group-avatar-actions {
  display: flex;
  gap: 0.25rem;
  align-items: center;
}

.picked-users {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem;
  max-height: 4.5rem;
  margin-bottom: 0.375rem;
  overflow-y: auto;
}

.picked-user {
  display: inline-flex;
  gap: 0.1875rem;
  align-items: center;
  max-width: 100%;
  padding: 0.125rem 0.375rem;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-primary);
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 999rem;
}

.picked-user svg {
  flex-shrink: 0;
  font-size: 0.625rem;
}

.picked-user:hover {
  background: var(--h-primary-soft-hover);
}

.user-picker-body {
  display: flex;
  flex-direction: column;
  height: 12rem;
  padding: 0;
  margin-top: 0.375rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.user-picker-body > :not(.h-virtual-list) {
  width: auto;
  margin-right: 0.25rem;
  margin-left: 0.25rem;
}

.picker-hint {
  padding: 1rem 0.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.user-picker-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.375rem;
  box-sizing: border-box;
  cursor: pointer;
  border-radius: 0.375rem;
}

.user-picker-row:hover {
  background: var(--h-hover);
}

.user-picker-row.picked {
  background: var(--h-primary-soft);
}

.user-picker-main,
.member-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.user-picker-name,
.member-name {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.user-picker-username,
.member-username {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.member-avatar {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: #fff;
  border-radius: 0.5rem;
}

.member-avatar.small {
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.625rem;
  border-radius: 0.4375rem;
}

.member-avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  border-radius: inherit;
}

.group-info-head {
  display: flex;
  gap: 0.75rem;
  align-items: flex-start;
  margin-bottom: 0.5rem;
}

.group-info-avatar {
  position: relative;
  flex-shrink: 0;
  padding: 0;
  cursor: default;
  border: 0;
  border-radius: 1rem;
}

.group-info-avatar.editable {
  cursor: pointer;
}

.group-info-avatar:disabled {
  opacity: 0.85;
}

.avatar-edit-badge {
  position: absolute;
  right: -0.25rem;
  bottom: -0.25rem;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 0.6875rem;
  color: var(--h-text-strong);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
  box-shadow: var(--h-shadow);
}

.group-info-title {
  flex: 1;
  min-width: 0;
}

.group-info-title .profile-name {
  margin: 0.125rem 0 0.125rem;
  overflow: hidden;
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.group-info-title .profile-meta {
  margin: 0 0 0.375rem;
  text-align: left;
}

.group-info-section {
  margin-bottom: 0.25rem;
}

.group-info-text {
  padding: 0.4375rem 0.625rem;
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--h-text);
  white-space: pre-wrap;
  word-break: break-word;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.group-info-save {
  display: flex;
  justify-content: flex-end;
  margin: 0.5rem 0 0.25rem;
}

.group-members-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 0.75rem 0 0.375rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
}

.member-list {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  max-height: 13rem;
  padding: 0.25rem;
  overflow-y: auto;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.member-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.3125rem 0.375rem;
  border-radius: 0.375rem;
}

.member-row:hover {
  background: var(--h-hover);
}

.role-badge {
  flex-shrink: 0;
  padding: 0.0625rem 0.3125rem;
  font-size: 0.5625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 999rem;
}

.group-info-footer {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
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

.msg-avatar.clickable,
.member-avatar.clickable {
  cursor: pointer;
}

.msg-avatar.clickable:hover,
.member-avatar.clickable:hover {
  filter: brightness(1.08);
}

.profile-hint {
  padding: 1.5rem 0.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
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

.empty-actions {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin-top: 0.25rem;
}

.empty-action {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
}

.empty-action.secondary {
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
}

.empty-action.secondary:hover {
  background: var(--h-hover);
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
  width: var(--h-sidebar-compact-width);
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
