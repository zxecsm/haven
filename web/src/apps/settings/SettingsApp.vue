<script setup lang="ts">
import {
  NButton,
  NCheckbox,
  NCheckboxGroup,
  NForm,
  NInput,
  NInputNumber,
  NSwitch,
  useMessage,
} from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { isTouchPointer } from '@/composables/useTouchDrag';
import { computed, onMounted, reactive, ref, watch } from 'vue';
import { useRouter } from 'vue-router';

import IconBell from '~icons/lucide/bell';
import IconCheck from '~icons/lucide/check';
import IconCopy from '~icons/lucide/copy';
import IconKey from '~icons/lucide/key';
import IconMonitor from '~icons/lucide/monitor';
import IconMusic from '~icons/lucide/music';
import IconSettings from '~icons/lucide/settings';
import IconShieldCheck from '~icons/lucide/shield-check';
import IconSmartphone from '~icons/lucide/smartphone';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUpload from '~icons/lucide/upload';
import IconUser from '~icons/lucide/user-round';

import { adminApi, type AdminConfigPatch } from '@/api/admin';
import { musicApi, type SubsonicAccountStatus } from '@/api/music';
import { notificationsApi } from '@/api/notifications';
import { userApi, type TwoFactorSetup } from '@/api/user';
import { tasksApi, type ThumbnailScope } from '@/api/tasks';
import { useTaskStore } from '@/stores/tasks';
import { canInstall, installGuide, isInstalled, promptInstall } from '@/composables/usePwaInstall';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { MAX_PINNED_APPS, useSettingsStore } from '@/stores/settings';
import { useWindowStore } from '@/stores/window';
import { appRegistry, type AppKey } from '@/desktop/registry';
import type {
  AdminConfig,
  APIToken,
  ForwardContentType,
  ForwardKind,
  ForwardMethod,
  LimitsConfig,
  NotificationSettings,
  RateLimitsConfig,
  User,
  UserSession,
} from '@/types/api';
import { useUploadStore } from '@/uploads/queue';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import VirtualList from '@/components/VirtualList.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import Select from '@/components/ui/Select.vue';
import { avatarOriginal } from '@/utils/avatar';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { formatLimitSize } from '@/utils/limits';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { isWakeLockSupported, keepAwakeStatus } from '@/utils/keepAwake';
import { scrollListToTop } from '@/utils/scroll';
import AdminLogs from './admin/AdminLogs.vue';
import AdminOverview from './admin/AdminOverview.vue';
import AdminPublicApi from './admin/AdminPublicApi.vue';
import AdminRuntime from './admin/AdminRuntime.vue';
import AdminUsers from './admin/AdminUsers.vue';

const auth = useAuthStore();
const realtime = useRealtimeStore();
const currentUser = computed(() => auth.user);
const avatarLimitText = computed(() => formatLimitSize(auth.runtimeLimits.avatarMaxBytes));
const uploads = useUploadStore();
const message = useMessage();
const dialog = useSafeDialog();
const router = useRouter();
const uiSettings = useSettingsStore();
const windows = useWindowStore();

type Tab = 'profile' | 'security' | 'desktop' | 'notify' | 'admin';
type AdminTab = 'overview' | 'users' | 'logs' | 'runtime' | 'settings' | 'api';
const tab = ref<Tab>('profile');
const adminTab = ref<AdminTab>('overview');
const adminBodyRef = ref<HTMLElement | null>(null);
watch(adminTab, () => {
  if (adminBodyRef.value) adminBodyRef.value.scrollTop = 0;
});
const ADMIN_TABS: Array<{ key: AdminTab; label: string }> = [
  { key: 'overview', label: '概览' },
  { key: 'users', label: '用户' },
  { key: 'logs', label: '日志' },
  { key: 'runtime', label: '运行环境' },
  { key: 'settings', label: '系统设置' },
  { key: 'api', label: '公开接口' },
];

const deleteAccountOpen = ref(false);
const deleteAccountBusy = ref(false);
const deleteAccountForm = ref({ password: '', code: '' });

const deleteAccountGuard = useDirtyForm(
  () => [deleteAccountForm.value.password, deleteAccountForm.value.code],
  () => {
    deleteAccountOpen.value = false;
  },
  '账号信息已经填写，关闭后不会保留。',
);
const { closeNow: closeDeleteAccountNow, confirmMaskClose: confirmDeleteAccountMask } =
  deleteAccountGuard;

const sessions = ref<UserSession[]>([]);
const sessionsLoading = ref(false);
const sessionsBusy = ref(false);
const selectedSessionIds = ref<Set<string>>(new Set());
const sessionSelectionAnchor = ref<string | null>(null);

const tokens = ref<APIToken[]>([]);
const tokensLoading = ref(false);
const tokensBusy = ref(false);
const tokensMax = ref(50);
const selectedTokenIds = ref<Set<string>>(new Set());
const tokenSelectionAnchor = ref<string | null>(null);
const tokenCreateOpen = ref(false);
const tokenCreateBusy = ref(false);
const tokenCreateForm = reactive({ name: '', expiry: '30', customDays: 30 });
const tokenCreatedOpen = ref(false);
const tokenCreatedValue = ref('');
const tokenPropsOpen = ref(false);
const tokenPropsTarget = ref<APIToken | null>(null);
const rootRef = ref<HTMLElement | null>(null);

const tokenCreateGuard = useDirtyForm(
  () => [tokenCreateForm.name, tokenCreateForm.expiry, tokenCreateForm.customDays],
  () => {
    tokenCreateOpen.value = false;
  },
  'Token 信息已经填写，关闭后不会保留。',
);
const { markClean: markTokenCreateClean, closeNow: closeTokenCreateNow, confirmMaskClose: confirmTokenCreateMask } =
  tokenCreateGuard;

const tokenExpiryOptions = [
  { label: '7 天', value: '7' },
  { label: '30 天', value: '30' },
  { label: '90 天', value: '90' },
  { label: '1 年', value: '365' },
  { label: '自定义天数', value: 'custom' },
  { label: '永不过期', value: 'never' },
];

const TABS: Array<{ key: Tab; label: string; icon: typeof IconUser }> = [
  { key: 'profile', label: '资料', icon: IconUser },
  { key: 'security', label: '安全', icon: IconShieldCheck },
  { key: 'desktop', label: '桌面', icon: IconMonitor },
  { key: 'notify', label: '通知与同步', icon: IconBell },
  { key: 'admin', label: '系统', icon: IconSettings },
];

const visibleTabs = computed(() =>
  TABS.filter(
    (item) =>
      item.key !== 'admin' || auth.user?.role === 'admin' || auth.user?.role === 'superadmin',
  ),
);

const desktopApps = computed(() =>
  (Object.keys(appRegistry) as AppKey[])
    .filter((key) => appRegistry[key].desktop)
    .map((key) => ({ key, ...appRegistry[key] })),
);

function toggleTaskbarPin(app: AppKey): void {
  if (!uiSettings.isPinned(app) && uiSettings.pinnedApps.length >= MAX_PINNED_APPS) {
    message.warning(`最多固定 ${MAX_PINNED_APPS} 个应用到任务栏`);
    return;
  }
  uiSettings.togglePinnedApp(app);
}

function openWelcome(): void {
  windows.open('welcome', { singleton: true });
}

const installLabel = computed(() =>
  isInstalled.value ? '已安装' : canInstall.value ? '安装到桌面' : '查看安装方法',
);

const wakeLockSupported = isWakeLockSupported();

const keepAwakeLabel = computed(() => {
  switch (keepAwakeStatus.value) {
    case 'pending':
      return '正在申请屏幕常亮…';
    case 'wake-lock':
      return '屏幕常亮已生效';
    case 'fallback':
      return '兼容模式运行中';
    case 'suspended':
      return '已挂起，回到前台后自动恢复';
    default:
      return '未生效';
  }
});

const realtimeLabel = computed(() => {
  switch (realtime.status) {
    case 'open':
      return '已连接';
    case 'connecting':
      return '连接中…';
    case 'closed':
      return '已断开，正在重连…';
    default:
      return '未连接';
  }
});

async function installApp(): Promise<void> {
  if (isInstalled.value) {
    message.success('已经安装到桌面');
    return;
  }
  const result = await promptInstall();
  if (result === 'accepted') {
    message.success('已添加到桌面');
    return;
  }
  if (result === 'dismissed') return;
  const guide = installGuide();
  dialog.info({ title: guide.title, content: guide.content, positiveText: '知道了' });
}

const isSuper = computed(() => auth.user?.role === 'superadmin');
const visibleAdminTabs = computed(() =>
  ADMIN_TABS.filter((item) => item.key !== 'api' || isSuper.value),
);

const profile = reactive({ username: '', displayName: '' });
const profileSaving = ref(false);
const avatarInput = ref<HTMLInputElement>();
const avatarBusy = ref(false);
const avatarViewerOpen = ref(false);
const avatarViewerImages = ref<ViewerImage[]>([]);

const passwordForm = reactive({ current: '', next: '', confirm: '' });
const passwordBusy = ref(false);

const twofa = reactive<{
  setup: TwoFactorSetup | null;
  password: string;
  code: string;
  busy: boolean;
  recoveryCodes: string[];
  remaining: number | null;
  disablePassword: string;
  disableCode: string;
  regenOpen: boolean;
  regenPassword: string;
  regenCode: string;
  regenBusy: boolean;
}>({
  setup: null,
  password: '',
  code: '',
  busy: false,
  recoveryCodes: [],
  remaining: null,
  disablePassword: '',
  disableCode: '',
  regenOpen: false,
  regenPassword: '',
  regenCode: '',
  regenBusy: false,
});

watch(
  () => auth.user?.twoFactorEnabled,
  (enabled) => {
    if (enabled) {
      void loadRecoveryCodeStatus();
      return;
    }
    twofa.recoveryCodes = [];
    twofa.remaining = null;
    twofa.disablePassword = '';
    twofa.disableCode = '';
    twofa.regenOpen = false;
    twofa.regenPassword = '';
    twofa.regenCode = '';
  },
);

const subsonic = ref<SubsonicAccountStatus | null>(null);
const subsonicLoading = ref(false);
const subsonicBusy = ref(false);
const subsonicPassword = ref('');
const subsonicBase = computed(() => window.location.origin);
const subsonicRest = computed(() => `${subsonicBase.value}/rest`);

const otherSessions = computed(() => sessions.value.filter((item) => !item.current));
const pagedSessions = computed(() => sessions.value);
/** 卡片高度受文字行高与“当前设备”徽标影响，实际行高交给 item-resizable 测量 */
const sessionRowSize = computed(() => Math.round(3.25 * BASE_FONT_SIZE * uiSettings.scale));
/** 与 VirtualList 的 padding-bottom 保持一致，避免最后一行下方的留白被裁掉 */
const SESSION_LIST_PADDING = 6;
const sessionListMaxHeight = computed(() => Math.round(22 * BASE_FONT_SIZE * uiSettings.scale));
/** 至少容纳一张设备卡片（含列表底部内边距），避免单条时列表过矮 */
const sessionListMinHeight = computed(() => sessionRowSize.value + SESSION_LIST_PADDING);
const sessionListHeight = computed(() =>
  Math.min(
    // 只作为测量完成前的初始高度；实际高度由 VirtualList 按内容测量后夹取
    Math.max(1, sessions.value.length) * sessionRowSize.value + SESSION_LIST_PADDING,
    sessionListMaxHeight.value,
  ),
);
const selectableSessions = computed(() => pagedSessions.value.filter((item) => !item.current));
const allSessionsSelected = computed(
  () =>
    selectableSessions.value.length > 0 &&
    selectableSessions.value.every((item) => selectedSessionIds.value.has(item.id)),
);

const tokenRowSize = computed(() => Math.round(3.25 * BASE_FONT_SIZE * uiSettings.scale));
const TOKEN_LIST_PADDING = 6;
const tokenListMaxHeight = computed(() => Math.round(22 * BASE_FONT_SIZE * uiSettings.scale));
const tokenListMinHeight = computed(() => tokenRowSize.value + TOKEN_LIST_PADDING);
const tokenListHeight = computed(() =>
  Math.min(
    Math.max(1, tokens.value.length) * tokenRowSize.value + TOKEN_LIST_PADDING,
    tokenListMaxHeight.value,
  ),
);
const allTokensSelected = computed(
  () =>
    tokens.value.length > 0 &&
    tokens.value.every((item) => selectedTokenIds.value.has(item.id)),
);

const notifyLoading = ref(false);
const forwardSaving = ref(false);
const forwardTesting = ref(false);
const receiveSaving = ref(false);
const receiveRotating = ref(false);

const notify = reactive({
  forward: {
    enabled: false,
    method: 'POST' as ForwardMethod,
    url: '',
    headers: '{}',
    body: '{\n  "title": "{{title}}",\n  "text": "{{text}}"\n}',
    contentType: 'application/json' as ForwardContentType,
    kinds: ['chat', 'presence', 'reminder'] as ForwardKind[],
  },
  receive: {
    enabled: false,
    token: '',
  },
});

const notifyBaseline = reactive({ forward: '', receive: '' });

function snapshotForward(): string {
  return JSON.stringify({
    enabled: notify.forward.enabled,
    method: notify.forward.method,
    url: notify.forward.url,
    headers: notify.forward.headers,
    body: notify.forward.body,
    contentType: notify.forward.contentType,
    kinds: [...notify.forward.kinds],
  });
}

function snapshotReceive(): string {
  return JSON.stringify({ ...notify.receive });
}

const methodOptions = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((value) => ({
  label: value,
  value,
}));

const contentTypeOptions = [
  { label: 'JSON', value: 'application/json' },
  { label: 'x-www-form-urlencoded', value: 'application/x-www-form-urlencoded' },
  { label: 'text/plain', value: 'text/plain' },
];

const forwardKindOptions: Array<{ label: string; value: ForwardKind }> = [
  { label: '聊天消息', value: 'chat' },
  { label: '待办提醒', value: 'reminder' },
  { label: '好友申请 / 通过', value: 'friend' },
  { label: '好友上下线', value: 'presence' },
  { label: '任务失败', value: 'task' },
  { label: '外部收信通知', value: 'external' },
];

const receiveUrl = computed(() =>
  notify.receive.token ? `${window.location.origin}/api/s/${notify.receive.token}` : '',
);

const allowRegister = ref(false);
const systemBusy = ref(false);
const libraryBusy = ref(false);
const trashBusy = ref(false);
const thumbBusy = ref(false);
const vacuumBusy = ref(false);
const configLoading = ref(false);
const configSaving = ref<Partial<Record<ConfigSectionKey, boolean>>>({});
const secretRotating = ref(false);
const adminConfig = ref<AdminConfig | null>(null);

const THUMB_SCOPE_OPTIONS: Array<{ value: ThumbnailScope; label: string }> = [
  { value: 'image-host', label: '图床' },
  { value: 'chat', label: '聊天' },
  { value: 'music', label: '音乐' },
  { value: 'wallpapers', label: '壁纸' },
  { value: 'avatars', label: '头像' },
  { value: 'files', label: '文件管理器' },
];
const thumbScopes = ref<ThumbnailScope[]>(THUMB_SCOPE_OPTIONS.map((item) => item.value));

const DEFAULT_LIMITS: LimitsConfig = {
  pageSize: 200,
  bulk: 5000,
  notes: { count: 10_000, folders: 1_000, depth: 8, direct: 1_000 },
  bookmarks: { count: 20_000, groups: 1_000, depth: 8 },
  images: { count: 10_000 },
  wallpapers: { count: 10_000 },
  music: {
    tracks: 10_000,
    playlists: 500,
    playlistTracks: 2_000,
    favorites: 2_000,
    favoritePlaylists: 2_000,
  },
  reminders: { pending: 5_000, total: 20_000 },
  ssh: {
    hosts: 1_000,
    groups: 200,
    groupDepth: 4,
    quickGroups: 100,
    quickCommandsPerGroup: 200,
    quickCommandsTotal: 2_000,
  },
  friends: { max: 5_000 },
  chat: { groupMembers: 200, groups: 0 },
  search: { engines: 20, history: 100 },
  files: {
    favorites: 200,
    history: 100,
    textFileMb: 10,
    offlineDownloadGb: 10,
    scanFiles: 5_000,
    scanErrors: 12,
    searchEntries: 200_000,
    searchDepth: 0,
    searchSnapshotTtlSec: 300,
    searchSnapshotsPerUser: 4,
    unzipMaxFiles: 20_000,
    unzipMaxGb: 20,
    unzipMaxRatio: 200,
  },
  shares: { maxExpireDays: 365 },
  clipboard: { maxMb: 2 },
  notifications: { max: 1_000 },
  tasks: { history: 100 },
};

const DEFAULT_RATE_LIMITS: RateLimitsConfig = {
  apiPerMinute: 600,
  authPasswordlessPerMinute: 20,
  authCaptchaPerMinute: 30,
  bookmarkMetadataPerMinute: 20,
  bookmarkIconPerMinute: 60,
  searchIconPerMinute: 20,
  shareUnlockPerMinute: 10,
  sshTestPerMinute: 5,
  forwardTestPerMinute: 5,
  subsonicAnonymousCoverPerMinute: 120,
  subsonicAuthenticatedPerMinute: 600,
  subsonicPerIpPerMinute: 600,
  subsonicStreamConcurrency: 32,
  subsonicStreamPerUserConcurrency: 6,
  subsonicStreamPerIpConcurrency: 6,
};

const DEFAULT_RETENTION: AdminConfig['retention'] = {
  libraryTrashDays: 7,
  fileTrashOrphanDays: 7,
  draftOrphanGraceMinutes: 60,
  staleUploadDays: 7,
  revokedShareDays: 30,
};

const DEFAULT_BOOKMARKS: AdminConfig['bookmarks'] = {
  metadataTimeoutMs: 9000,
  iconTimeoutMs: 6000,
  maxPageKb: 1024,
  maxIconKb: 512,
  iconCacheSuccessMinutes: 30,
  iconCacheFailureMinutes: 60,
  faviconCacheDays: 7,
};

const DEFAULT_CHAT: AdminConfig['chat'] = {
  friendRequestTtlDays: 30,
  friendRequestRetentionDays: 90,
  nudgeCooldownSeconds: 30,
  presenceOfflineDelaySeconds: 15,
};

type ConfigSectionKey =
  | 'uploads'
  | 'sessions'
  | 'shares'
  | 'logs'
  | 'forward'
  | 'retention'
  | 'limitsNotes'
  | 'limitsBookmarks'
  | 'limitsMedia'
  | 'limitsReminders'
  | 'limitsSSH'
  | 'limitsChat'
  | 'limitsSearch'
  | 'limitsFiles'
  | 'limitsSharing'
  | 'limitsNotify'
  | 'limitsGeneral'
  | 'rateLimits'
  | 'bookmarks'
  | 'chat'
  | 'ssh'
  | 'operations'
  | 'files'
  | 'customCode';

const UPLOADS_SIZE_KEYS = [
  'fileManager',
  'chatImage',
  'chatVoice',
  'chatFile',
  'imageHost',
  'wallpaper',
  'avatar',
  'music',
  'musicCover',
  'musicVideo',
  'maxFileSize',
  'chunkMinSize',
  'chunkMaxSize',
] as const;
type UploadsSizeKey = (typeof UPLOADS_SIZE_KEYS)[number];

const uploadsRawBytes = ref<Partial<Record<UploadsSizeKey, number>>>({});
const libraryTrashDays = computed(
  () => adminConfig.value?.retention.libraryTrashDays ?? DEFAULT_RETENTION.libraryTrashDays,
);

const configForm = ref({
  allowConfigDir: false,
  filesRevisionMaxCount: 20,
  filesRevisionMaxFileMb: 100,
  filesRevisionMaxUserMb: 500,
  uploads: {
    fileManager: 10240,
    chatImage: 20,
    chatVoice: 10,
    chatFile: 10240,
    imageHost: 20,
    wallpaper: 20,
    avatar: 5,
    music: 50,
    musicCover: 5,
    musicVideo: 200,
    maxFileSize: 10240,
    chunkMinSize: 4,
    chunkMaxSize: 50,
    maxSessionsPerUser: 20,
    maxStagingBytesPerUser: 20480,
    maxStagingBytesTotal: 102400,
    minFreeDiskBytes: 5120,
    maxSessionLifetimeHours: 24,
  },
  sessionDays: 7,
  sessionMaxPerUser: 100,
  sessionMaxLifetimeDays: 60,
  sessionTokenMaxPerUser: 50,
  loginWindowMinutes: 30,
  loginMaxAttempts: 30,
  loginCaptchaEnabled: true,
  loginCaptchaThreshold: 5,
  loginCaptchaWindowMinutes: 15,
  loginCaptchaDurationMinutes: 30,
  captchaTtlSeconds: 120,
  shareMonthlyLimit: 100,
  logRetentionDays: 14,
  logMaxFileMb: 10,
  forwardRetries: 1,
  forwardTimeoutSeconds: 10,
  chatQuietMs: 1000,
  chatMaxWaitMs: 10000,
  forwardMaxActive: 20,
  forwardMaxActivePerUser: 3,
  offlineDownloadTimeoutSeconds: 20,
  limits: structuredClone(DEFAULT_LIMITS),
  rateLimits: structuredClone(DEFAULT_RATE_LIMITS),
  retention: structuredClone(DEFAULT_RETENTION),
  bookmarks: structuredClone(DEFAULT_BOOKMARKS),
  chat: structuredClone(DEFAULT_CHAT),
  ssh: {
    connectTimeoutSeconds: 9,
    testTimeoutSeconds: 12,
    keepaliveIntervalSeconds: 15,
    keepaliveTimeoutSeconds: 10,
    terminalHeartbeatIntervalSeconds: 25,
    terminalHeartbeatTimeoutSeconds: 100,
    sftpIdleTimeoutMinutes: 30,
    maxTerminalSessionsPerUser: 20,
    maxSftpSessionsPerUser: 4,
  },
  operations: {
    restartCooldownSeconds: 30,
    reminderSchedulerIntervalSeconds: 30,
  },
  customHead: '',
  customBody: '',
});

const loginLimitHint = computed(
  () =>
    `同一个 IP 在 ${configForm.value.loginWindowMinutes} 分钟内登录或注册失败 ${configForm.value.loginMaxAttempts} 次后，会被暂停这些请求，直到这个时间段结束。只影响该 IP，不会锁死账号；免密登录请求另有按 IP 的每分钟限额。`,
);

const loginCaptchaHint = computed(() =>
  configForm.value.loginCaptchaEnabled
    ? `开启后：注册与免密登录始终需要点选文字验证码；同一账号在 ${configForm.value.loginCaptchaWindowMinutes} 分钟内密码错误达到 ${configForm.value.loginCaptchaThreshold} 次后，之后每次登录（无论 IP 是否变化）都需要先完成验证码；同一分享密码在 ${configForm.value.loginCaptchaWindowMinutes} 分钟内输错达到 ${configForm.value.loginCaptchaThreshold} 次后，解锁分享也需要验证码。登录或解锁成功后解除对应标记，标记在最后一次失败后保持 ${configForm.value.loginCaptchaDurationMinutes} 分钟。`
    : '当前已关闭图片验证码：注册、免密登录、登录失败与分享密码输错都不会要求点选文字验证码。',
);

const taskStore = useTaskStore();

function syncFromUser(): void {
  const user = auth.user;
  if (!user) return;
  profile.username = user.username;
  profile.displayName = user.displayName;
}

// 只在登录用户变化时同步资料表单，避免上传头像/切换设置时冲掉正在编辑的输入
watch(() => auth.user?.id, syncFromUser, { immediate: true });

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'user') return;
    const data = event.data as {
      kind?: string;
      settings?: {
        stealth: boolean;
        allowRemoteLogin: boolean;
        forwardEnabled: boolean;
        forwardUrl: string;
        twoFactorEnabled: boolean;
      };
    } | null;
    if (data?.kind !== 'account-settings') return;
    if (data.settings && auth.user) {
      auth.setUser({
        ...auth.user,
        stealth: data.settings.stealth,
        allowRemoteLogin: data.settings.allowRemoteLogin,
        forwardEnabled: data.settings.forwardEnabled,
        forwardUrl: data.settings.forwardUrl,
        twoFactorEnabled: data.settings.twoFactorEnabled,
      });
    }
    void loadNotifySettings(true);
  },
);

onMounted(async () => {
  void loadNotifySettings();
  void loadSessions();
  void loadTokens();
  void loadSubsonic();
  if (auth.user?.twoFactorEnabled) void loadRecoveryCodeStatus();
  if (auth.user?.role === 'admin' || auth.user?.role === 'superadmin') {
    void loadAdminConfig();
    try {
      allowRegister.value = (await userApi.systemSettings()).allowRegister;
    } catch {
      // 系统设置加载失败不阻塞其它设置
    }
  }
});

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败，请重试';
}

function applyUser(user: typeof auth.user): void {
  if (user) auth.setUser(user);
}

/* ------------------------------- 资料 ------------------------------- */

async function saveProfile(): Promise<void> {
  const username = profile.username.trim();
  if (!/^[A-Za-z0-9_]{2,32}$/.test(username)) {
    message.warning('用户名只能包含字母、数字和下划线，长度 2-32');
    return;
  }
  profileSaving.value = true;
  try {
    const updated = await userApi.updateProfile({
      username,
      displayName: profile.displayName.trim(),
    });
    applyUser(updated);
    profile.username = updated.username;
    profile.displayName = updated.displayName;
    message.success('资料已保存');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    profileSaving.value = false;
  }
}

function onAvatarChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;

  avatarBusy.value = true;
  uploads.enqueue({
    target: 'avatar',
    file,
    onSettled: () => {
      avatarBusy.value = false;
    },
    onSuccess: (result) => {
      applyUser(result as User);
      message.success('头像已更新');
    },
    onError: (error) => {
      message.error(errorText(error));
    },
  });
}

function openAvatarPreview(): void {
  const src = avatarOriginal(auth.user?.avatar);
  if (!src || !showAvatar(auth.user?.avatar)) return;
  avatarViewerImages.value = [
    {
      src,
      name: `${auth.user?.displayName || auth.user?.username || '用户'}的头像`,
      downloadUrl: src,
    },
  ];
  avatarViewerOpen.value = true;
}

function removeAvatar(): void {
  dialog.warning({
    title: '删除头像',
    content: '头像会恢复为用户名首字母。',
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        applyUser(await userApi.removeAvatar());
      } catch (error) {
        message.error(errorText(error));
      }
    },
  });
}

/* ------------------------------- 安全 ------------------------------- */

async function loadSessions(): Promise<void> {
  sessionsLoading.value = true;
  try {
    sessions.value = (await userApi.sessions()).items;
    selectedSessionIds.value = new Set();
    sessionSelectionAnchor.value = null;
  } catch (error) {
    message.error(errorText(error));
  } finally {
    sessionsLoading.value = false;
  }
}

function clearSessionSelection(): void {
  selectedSessionIds.value = new Set();
  sessionSelectionAnchor.value = null;
}

function toggleSession(id: string): void {
  const next = new Set(selectedSessionIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedSessionIds.value = next;
  sessionSelectionAnchor.value = id;
}

/** Shift 选择：从锚点到当前项之间的所有可操作设备 */
function selectSessionRange(id: string): void {
  const list = selectableSessions.value.map((item) => item.id);
  const to = list.indexOf(id);
  if (to < 0) return;

  const anchor = sessionSelectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selectedSessionIds.value = new Set([id]);
    sessionSelectionAnchor.value = id;
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedSessionIds.value = new Set(list.slice(start, end + 1));
  sessionSelectionAnchor.value = id;
}

function onSessionCheckClick(id: string, event: MouseEvent): void {
  if (!event.shiftKey) return;
  event.preventDefault();
  event.stopPropagation();
  selectSessionRange(id);
}

function onSessionRowClick(item: UserSession, event: MouseEvent): void {
  if (item.current) return;
  const target = event.target as HTMLElement | null;
  if (target?.closest('button, a, input, .session-check-wrap')) return;
  if (event.shiftKey) {
    event.preventDefault();
    selectSessionRange(item.id);
    return;
  }
  if (selectedSessionIds.value.size > 0 && isTouchPointer()) {
    event.preventDefault();
    toggleSession(item.id);
  }
}

/** 触摸端长按登录设备：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onSessionLongPress(item: UserSession): void {
  if (item.current) return;
  const selected = selectedSessionIds.value.has(item.id);
  const action = resolveLongPressSelectAction({
    hasSelection: selectedSessionIds.value.size > 0,
    hasAnchor: Boolean(sessionSelectionAnchor.value),
    selected,
  });
  if (action === 'enter') {
    if (!selected) toggleSession(item.id);
    else sessionSelectionAnchor.value = item.id;
    return;
  }
  if (action === 'reanchor') {
    sessionSelectionAnchor.value = item.id;
    return;
  }
  selectSessionRange(item.id);
}

function toggleAllSessions(): void {
  sessionSelectionAnchor.value = null;
  if (allSessionsSelected.value) {
    clearSessionSelection();
    return;
  }
  selectedSessionIds.value = new Set(selectableSessions.value.map((item) => item.id));
}

function revokeSelectedSessions(): void {
  const ids = [...selectedSessionIds.value];
  if (ids.length === 0) return;
  dialog.warning({
    title: '退出登录设备',
    content: `确定让选中的 ${ids.length} 台设备退出登录吗？`,
    positiveText: '退出设备',
    negativeText: '取消',
    onPositiveClick: async () => {
      sessionsBusy.value = true;
      try {
        const result = await userApi.revokeSessions(ids);
        message.success(`已退出 ${result.revoked} 台设备`);
        const revoked = new Set(ids);
        sessions.value = sessions.value.filter((item) => !revoked.has(item.id));
        clearSessionSelection();
      } catch (error) {
        message.error(errorText(error));
      } finally {
        sessionsBusy.value = false;
      }
    },
  });
}

function formatSessionTime(ms: number): string {
  const diff = Date.now() - ms;
  if (diff < 60_000) return '刚刚';
  if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`;
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`;
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function revokeSession(item: UserSession): void {
  dialog.warning({
    title: '退出登录设备',
    content: `确定让「${item.device}」退出登录吗？该设备需要重新输入账号密码。`,
    positiveText: '退出',
    negativeText: '取消',
    onPositiveClick: async () => {
      sessionsBusy.value = true;
      try {
        await userApi.revokeSession(item.id);
        message.success('该设备已退出');
        sessions.value = sessions.value.filter((session) => session.id !== item.id);
        selectedSessionIds.value = new Set(
          [...selectedSessionIds.value].filter((id) => id !== item.id),
        );
        if (sessionSelectionAnchor.value === item.id) sessionSelectionAnchor.value = null;
      } catch (error) {
        message.error(errorText(error));
      } finally {
        sessionsBusy.value = false;
      }
    },
  });
}

function revokeOtherSessions(): void {
  if (otherSessions.value.length === 0) return;
  dialog.warning({
    title: '退出其他设备',
    content: `确定让其他 ${otherSessions.value.length} 台设备退出登录吗？当前设备会保持登录。`,
    positiveText: '全部退出',
    negativeText: '取消',
    onPositiveClick: async () => {
      sessionsBusy.value = true;
      try {
        const result = await userApi.revokeOtherSessions();
        message.success(`已退出 ${result.revoked} 台设备`);
        sessions.value = sessions.value.filter((session) => session.current);
        clearSessionSelection();
      } catch (error) {
        message.error(errorText(error));
      } finally {
        sessionsBusy.value = false;
      }
    },
  });
}

async function loadTokens(): Promise<void> {
  tokensLoading.value = true;
  try {
    const result = await userApi.tokens();
    tokens.value = result.items;
    tokensMax.value = result.max;
    selectedTokenIds.value = new Set();
    tokenSelectionAnchor.value = null;
  } catch (error) {
    message.error(errorText(error));
  } finally {
    tokensLoading.value = false;
  }
}

function clearTokenSelection(): void {
  selectedTokenIds.value = new Set();
  tokenSelectionAnchor.value = null;
}

function toggleToken(id: string): void {
  const next = new Set(selectedTokenIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedTokenIds.value = next;
  tokenSelectionAnchor.value = id;
}

function selectTokenRange(id: string): void {
  const list = tokens.value.map((item) => item.id);
  const to = list.indexOf(id);
  if (to < 0) return;
  const anchor = tokenSelectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selectedTokenIds.value = new Set([id]);
    tokenSelectionAnchor.value = id;
    return;
  }
  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedTokenIds.value = new Set(list.slice(start, end + 1));
  tokenSelectionAnchor.value = id;
}

function onTokenCheckClick(id: string, event: MouseEvent): void {
  if (!event.shiftKey) return;
  event.preventDefault();
  event.stopPropagation();
  selectTokenRange(id);
}

function onTokenRowClick(item: APIToken, event: MouseEvent): void {
  const target = event.target as HTMLElement | null;
  if (target?.closest('button, a, input, .session-check-wrap')) return;
  if (event.shiftKey) {
    event.preventDefault();
    selectTokenRange(item.id);
    return;
  }
  if (selectedTokenIds.value.size > 0 && isTouchPointer()) {
    event.preventDefault();
    toggleToken(item.id);
    return;
  }
  openTokenProps(item);
}

function openTokenProps(item: APIToken): void {
  tokenPropsTarget.value = item;
  tokenPropsOpen.value = true;
}

function onTokenLongPress(item: APIToken): void {
  const selected = selectedTokenIds.value.has(item.id);
  const action = resolveLongPressSelectAction({
    hasSelection: selectedTokenIds.value.size > 0,
    hasAnchor: Boolean(tokenSelectionAnchor.value),
    selected,
  });
  if (action === 'enter') {
    if (!selected) toggleToken(item.id);
    else tokenSelectionAnchor.value = item.id;
    return;
  }
  if (action === 'reanchor') {
    tokenSelectionAnchor.value = item.id;
    return;
  }
  selectTokenRange(item.id);
}

function toggleAllTokens(): void {
  tokenSelectionAnchor.value = null;
  if (allTokensSelected.value) {
    clearTokenSelection();
    return;
  }
  selectedTokenIds.value = new Set(tokens.value.map((item) => item.id));
}

function openCreateToken(): void {
  tokenCreateForm.name = '';
  tokenCreateForm.expiry = '30';
  tokenCreateForm.customDays = 30;
  tokenCreateOpen.value = true;
  markTokenCreateClean();
}

function closeCreateToken(): void {
  if (tokenCreateBusy.value) return;
  closeTokenCreateNow();
}

async function submitCreateToken(): Promise<void> {
  const name = tokenCreateForm.name.trim();
  if (!name) {
    message.warning('请输入 Token 名称');
    return;
  }
  if (name.length > 64) {
    message.warning('名称不能超过 64 个字符');
    return;
  }
  let expiresAt: number | null = null;
  if (tokenCreateForm.expiry === 'custom') {
    const days = Math.floor(Number(tokenCreateForm.customDays));
    if (!Number.isFinite(days) || days < 1 || days > 3650) {
      message.warning('自定义有效期需为 1-3650 天');
      return;
    }
    expiresAt = Date.now() + days * 86_400_000;
  } else if (tokenCreateForm.expiry !== 'never') {
    expiresAt = Date.now() + Number(tokenCreateForm.expiry) * 86_400_000;
  }
  tokenCreateBusy.value = true;
  try {
    const result = await userApi.createToken({ name, expiresAt });
    tokenCreatedValue.value = result.token;
    closeTokenCreateNow();
    tokenCreatedOpen.value = true;
    await loadTokens();
  } catch (error) {
    message.error(errorText(error));
  } finally {
    tokenCreateBusy.value = false;
  }
}

async function copyCreatedToken(): Promise<void> {
  if (!tokenCreatedValue.value) return;
  try {
    await navigator.clipboard.writeText(tokenCreatedValue.value);
    message.success('Token 已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

function revokeToken(item: APIToken): void {
  dialog.warning({
    title: '撤销访问 Token',
    content: `确定撤销「${item.name}」吗？使用该 Token 的请求会立即失效。`,
    positiveText: '撤销',
    negativeText: '取消',
    onPositiveClick: async () => {
      tokensBusy.value = true;
      try {
        await userApi.revokeToken(item.id);
        message.success('Token 已撤销');
        tokens.value = tokens.value.filter((token) => token.id !== item.id);
        selectedTokenIds.value = new Set(
          [...selectedTokenIds.value].filter((id) => id !== item.id),
        );
        if (tokenSelectionAnchor.value === item.id) tokenSelectionAnchor.value = null;
      } catch (error) {
        message.error(errorText(error));
      } finally {
        tokensBusy.value = false;
      }
    },
  });
}

function revokeSelectedTokens(): void {
  const ids = [...selectedTokenIds.value];
  if (ids.length === 0) return;
  dialog.warning({
    title: '撤销访问 Token',
    content: `确定撤销选中的 ${ids.length} 个 Token 吗？使用它们的请求会立即失效。`,
    positiveText: '撤销',
    negativeText: '取消',
    onPositiveClick: async () => {
      tokensBusy.value = true;
      try {
        const result = await userApi.revokeTokens(ids);
        message.success(`已撤销 ${result.revoked} 个 Token`);
        const revoked = new Set(ids);
        tokens.value = tokens.value.filter((item) => !revoked.has(item.id));
        clearTokenSelection();
      } catch (error) {
        message.error(errorText(error));
      } finally {
        tokensBusy.value = false;
      }
    },
  });
}

function revokeAllTokens(): void {
  if (tokens.value.length === 0) return;
  dialog.warning({
    title: '清空访问 Token',
    content: `确定撤销全部 ${tokens.value.length} 个访问 Token 吗？使用它们的请求会立即失效。`,
    positiveText: '全部撤销',
    negativeText: '取消',
    onPositiveClick: async () => {
      tokensBusy.value = true;
      try {
        const result = await userApi.revokeAllTokens();
        message.success(`已撤销 ${result.revoked} 个 Token`);
        tokens.value = [];
        clearTokenSelection();
      } catch (error) {
        message.error(errorText(error));
      } finally {
        tokensBusy.value = false;
      }
    },
  });
}

function formatTokenExpiry(expiresAt: number): string {
  if (!expiresAt) return '永不过期';
  const date = new Date(expiresAt);
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(
    date.getDate(),
  ).padStart(2, '0')} ${String(date.getHours()).padStart(2, '0')}:${String(
    date.getMinutes(),
  ).padStart(2, '0')}`;
}

function formatTokenLastUsed(lastUsedAt: number): string {
  if (!lastUsedAt) return '从未使用';
  return formatSessionTime(lastUsedAt);
}

function tokenScopesText(scopes: string[]): string {
  const areas = new Set<string>();
  for (const scope of scopes) {
    const [area, action] = scope.split(':');
    if (area && action) {
      const areaLabel = area === 'notes' ? '笔记' : area === 'bookmarks' ? '书签' : '待办';
      const actionLabel = action === 'read' ? '查询' : '新增';
      areas.add(`${areaLabel}${actionLabel}`);
    }
  }
  return [...areas].join(' / ') || '无权限';
}

async function changePassword(): Promise<void> {
  if (passwordForm.next !== passwordForm.confirm) {
    message.warning('两次输入的新密码不一致');
    return;
  }
  if (passwordForm.next.length < 6 || passwordForm.next.length > 128) {
    message.warning('新密码长度需为 6-128 位');
    return;
  }
  if (passwordForm.next === passwordForm.current) {
    message.warning('新密码不能与当前密码相同');
    return;
  }

  passwordBusy.value = true;
  try {
    await userApi.changePassword(passwordForm.current, passwordForm.next);
    passwordForm.current = '';
    passwordForm.next = '';
    passwordForm.confirm = '';
    message.success('密码已修改，其它设备已退出登录');
    void loadSessions();
  } catch (error) {
    message.error(errorText(error));
  } finally {
    passwordBusy.value = false;
  }
}

async function setupTwoFactor(): Promise<void> {
  if (!twofa.password) {
    message.warning('请输入当前密码');
    return;
  }
  twofa.busy = true;
  try {
    twofa.setup = await userApi.setupTwoFactor(twofa.password);
    twofa.password = '';
    twofa.code = '';
  } catch (error) {
    message.error(errorText(error));
  } finally {
    twofa.busy = false;
  }
}

async function enableTwoFactor(): Promise<void> {
  const code = twofa.code.trim();
  if (!code) {
    message.warning('请输入 6 位验证码');
    return;
  }
  twofa.busy = true;
  try {
    const result = await userApi.enableTwoFactor(code);
    applyUser(result.user);
    twofa.recoveryCodes = result.recoveryCodes;
    twofa.remaining = result.recoveryCodes.length;
    twofa.setup = null;
    twofa.password = '';
    twofa.code = '';
    message.success('两步验证已开启，其它设备已退出登录，请保存恢复码');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    twofa.busy = false;
  }
}

async function loadRecoveryCodeStatus(): Promise<void> {
  if (!auth.user?.twoFactorEnabled) return;
  try {
    twofa.remaining = (await userApi.recoveryCodesStatus()).remaining;
  } catch {
    twofa.remaining = null;
  }
}

async function disableTwoFactor(): Promise<void> {
  if (!twofa.disablePassword) {
    message.warning('请输入当前密码');
    return;
  }
  const code = twofa.disableCode.trim();
  if (!code) {
    message.warning('请输入 6 位动态码或恢复码');
    return;
  }
  twofa.busy = true;
  try {
    applyUser(await userApi.disableTwoFactor(twofa.disablePassword, code));
    twofa.disablePassword = '';
    twofa.disableCode = '';
    twofa.recoveryCodes = [];
    twofa.remaining = null;
    twofa.regenOpen = false;
    twofa.regenPassword = '';
    twofa.regenCode = '';
    message.success('两步验证已关闭，其它设备已退出登录');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    twofa.busy = false;
  }
}

function toggleRegenerateForm(): void {
  twofa.regenOpen = !twofa.regenOpen;
  if (!twofa.regenOpen) {
    twofa.regenPassword = '';
    twofa.regenCode = '';
  }
}

async function regenerateRecoveryCodes(): Promise<void> {
  if (!twofa.regenPassword) {
    message.warning('请输入当前密码');
    return;
  }
  const code = twofa.regenCode.trim();
  if (!code) {
    message.warning('请输入 6 位动态码或恢复码');
    return;
  }
  twofa.regenBusy = true;
  try {
    const result = await userApi.regenerateRecoveryCodes(twofa.regenPassword, code);
    twofa.recoveryCodes = result.recoveryCodes;
    twofa.remaining = result.recoveryCodes.length;
    twofa.regenOpen = false;
    twofa.regenPassword = '';
    twofa.regenCode = '';
    message.success('恢复码已重新生成，旧恢复码全部失效');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    twofa.regenBusy = false;
  }
}

async function copyRecoveryCodes(): Promise<void> {
  if (!twofa.recoveryCodes.length) return;
  try {
    await navigator.clipboard.writeText(twofa.recoveryCodes.join('\n'));
    message.success('恢复码已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

function dismissRecoveryCodes(): void {
  twofa.recoveryCodes = [];
}

async function copySecret(): Promise<void> {
  if (!twofa.setup) return;
  try {
    await navigator.clipboard.writeText(twofa.setup.secret);
    message.success('密钥已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

async function toggleRemoteLogin(value: boolean): Promise<void> {
  try {
    applyUser(await userApi.updateProfile({ allowRemoteLogin: value }));
    message.success(value ? '已开启免密登录' : '已关闭免密登录');
  } catch (error) {
    message.error(errorText(error));
  }
}

/* ---------------------------- Subsonic 音乐服务 ---------------------------- */

async function loadSubsonic(): Promise<void> {
  subsonicLoading.value = true;
  try {
    subsonic.value = await musicApi.subsonicStatus();
  } catch {
    // 加载失败时保留“未启用”的默认展示
  } finally {
    subsonicLoading.value = false;
  }
}

async function rotateSubsonicPassword(force = false): Promise<void> {
  if (!force && subsonic.value?.hasPassword) {
    dialog.warning({
      title: '重新生成 Subsonic 密码',
      content: '旧密码会立即失效，已经配置过的 Subsonic 客户端需要重新填写新密码。',
      positiveText: '重新生成',
      negativeText: '取消',
      onPositiveClick: () => rotateSubsonicPassword(true),
    });
    return;
  }

  subsonicBusy.value = true;
  try {
    const result = await musicApi.createSubsonicPassword();
    subsonic.value = result;
    subsonicPassword.value = result.password ?? '';
    message.success('已生成 Subsonic 密码，请立即复制');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    subsonicBusy.value = false;
  }
}

async function toggleSubsonic(value: boolean): Promise<void> {
  subsonicBusy.value = true;
  try {
    subsonic.value = await musicApi.setSubsonicEnabled(value);
    message.success(value ? 'Subsonic 接口已启用' : 'Subsonic 接口已停用');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    subsonicBusy.value = false;
  }
}

async function removeSubsonic(): Promise<void> {
  dialog.warning({
    title: '删除 Subsonic 凭据',
    content: '删除后所有 Subsonic 客户端都会立即断开，需要重新生成密码才能继续使用。',
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      subsonicBusy.value = true;
      try {
        subsonic.value = await musicApi.removeSubsonicPassword();
        subsonicPassword.value = '';
        message.success('Subsonic 凭据已删除');
      } catch (error) {
        message.error(errorText(error));
      } finally {
        subsonicBusy.value = false;
      }
    },
  });
}

async function copySubsonicPassword(): Promise<void> {
  if (!subsonicPassword.value) return;
  try {
    await navigator.clipboard.writeText(subsonicPassword.value);
    message.success('密码已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

async function copySubsonicServer(): Promise<void> {
  try {
    await navigator.clipboard.writeText(subsonicBase.value);
    message.success('服务器地址已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

async function copySubsonicRest(): Promise<void> {
  try {
    await navigator.clipboard.writeText(subsonicRest.value);
    message.success('完整接口地址已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

function openDeleteAccount(): void {
  deleteAccountForm.value.password = '';
  deleteAccountForm.value.code = '';
  deleteAccountOpen.value = true;
  deleteAccountGuard.markClean();
}

async function submitDeleteAccount(): Promise<void> {
  if (!deleteAccountForm.value.password) {
    message.warning('请输入当前密码');
    return;
  }
  if (auth.user?.twoFactorEnabled && !/^\d{6}$/.test(deleteAccountForm.value.code)) {
    message.warning('请输入 6 位两步验证码');
    return;
  }

  deleteAccountBusy.value = true;
  try {
    await userApi.deleteAccount(
      deleteAccountForm.value.password,
      deleteAccountForm.value.code || undefined,
    );
    closeDeleteAccountNow();
    // 注销账号后清除本机所有本地数据，避免残留的账号信息被再次使用
    try {
      localStorage.clear();
      sessionStorage.clear();
    } catch {
      // 隐私模式下存储可能不可写
    }
    auth.setUser(null);
    await router.replace({ name: 'login' });
  } catch (error) {
    message.error(errorText(error));
  } finally {
    deleteAccountBusy.value = false;
  }
}

/* --------------------------- 通知与同步 --------------------------- */

async function toggleStealth(value: boolean): Promise<void> {
  try {
    applyUser(await userApi.updateProfile({ stealth: value }));
  } catch (error) {
    message.error(errorText(error));
  }
}

function applyForwardSettings(settings: NotificationSettings): void {
  notify.forward.enabled = settings.forward.enabled;
  notify.forward.method = settings.forward.method;
  notify.forward.url = settings.forward.url;
  notify.forward.headers = JSON.stringify(settings.forward.headers, null, 2);
  notify.forward.body = settings.forward.body;
  notify.forward.contentType = settings.forward.contentType;
  notify.forward.kinds = settings.forward.kinds.length
    ? [...settings.forward.kinds]
    : ['chat', 'presence', 'reminder'];
  notifyBaseline.forward = snapshotForward();
}

function applyReceiveSettings(settings: NotificationSettings): void {
  notify.receive.enabled = settings.receive.enabled;
  notify.receive.token = settings.receive.token;
  notifyBaseline.receive = snapshotReceive();
}

function applyNotifySettings(settings: NotificationSettings): void {
  applyForwardSettings(settings);
  applyReceiveSettings(settings);
}

/**
 * 拉取通知设置；preserveDirty 用于实时同步：
 * 已经修改但未保存的区块保留本地草稿，只刷新没有改动的区块。
 */
async function loadNotifySettings(preserveDirty = false): Promise<void> {
  notifyLoading.value = true;
  try {
    const settings = await notificationsApi.settings();
    if (!preserveDirty) {
      applyNotifySettings(settings);
      return;
    }
    if (snapshotForward() === notifyBaseline.forward) applyForwardSettings(settings);
    if (snapshotReceive() === notifyBaseline.receive) applyReceiveSettings(settings);
  } catch (error) {
    message.error(errorText(error));
  } finally {
    notifyLoading.value = false;
  }
}

function parseHeadersDraft(): Record<string, string> | null {
  try {
    const parsed = JSON.parse(notify.forward.headers || '{}') as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      message.error('请求头必须是 JSON 对象');
      return null;
    }
    const headers: Record<string, string> = {};
    for (const [key, value] of Object.entries(parsed)) {
      if (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean') {
        message.error(`请求头 ${key} 必须是字符串`);
        return null;
      }
      headers[key] = String(value);
    }
    return headers;
  } catch {
    message.error('请求头不是合法的 JSON');
    return null;
  }
}

function forwardDraft() {
  return {
    enabled: notify.forward.enabled,
    method: notify.forward.method,
    url: notify.forward.url.trim(),
    body: notify.forward.body,
    contentType: notify.forward.contentType,
    kinds: [...notify.forward.kinds],
  };
}

async function saveForwarding(): Promise<void> {
  const headers = parseHeadersDraft();
  if (!headers) return;

  forwardSaving.value = true;
  try {
    applyForwardSettings(
      await notificationsApi.saveSettings({
        forward: { ...forwardDraft(), headers },
      }),
    );
    message.success('转发设置已保存');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    forwardSaving.value = false;
  }
}

async function testForwarding(): Promise<void> {
  const headers = parseHeadersDraft();
  if (!headers) return;

  forwardTesting.value = true;
  try {
    const result = await notificationsApi.testForward({
      ...forwardDraft(),
      enabled: true,
      headers,
    });
    const content = [
      `HTTP ${result.status}`,
      `尝试 ${result.attempts} 次`,
      `耗时 ${result.durationMs} ms`,
      result.response ? `响应：${result.response}` : '响应为空',
    ].join('\n');
    if (result.ok) dialog.success({ title: '测试发送成功', content });
    else dialog.error({ title: '目标接口返回失败', content });
  } catch (error) {
    message.error(errorText(error));
  } finally {
    forwardTesting.value = false;
  }
}

async function saveReceive(): Promise<void> {
  receiveSaving.value = true;
  try {
    applyReceiveSettings(
      await notificationsApi.saveSettings({
        receive: { enabled: notify.receive.enabled },
      }),
    );
    message.success(notify.receive.enabled ? '收信接口已开启' : '收信接口已关闭');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    receiveSaving.value = false;
  }
}

function rotateReceiveToken(): void {
  dialog.warning({
    title: '重新生成收信地址',
    content: '旧地址会立即失效，已经使用旧地址的外部应用需要重新配置。',
    positiveText: '重新生成',
    negativeText: '取消',
    onPositiveClick: async () => {
      receiveRotating.value = true;
      try {
        const result = await notificationsApi.rotateReceiveToken();
        notify.receive.token = result.token;
        notifyBaseline.receive = snapshotReceive();
        message.success('收信地址已更新');
      } catch (error) {
        message.error(errorText(error));
      } finally {
        receiveRotating.value = false;
      }
    },
  });
}

async function copyReceiveUrl(): Promise<void> {
  if (!receiveUrl.value) return;
  try {
    await navigator.clipboard.writeText(receiveUrl.value);
    message.success('收信地址已复制');
  } catch {
    message.error('复制失败，请手动选择');
  }
}

/* ------------------------------- 系统 ------------------------------- */

async function toggleRegister(value: boolean): Promise<void> {
  systemBusy.value = true;
  try {
    allowRegister.value = (
      await userApi.updateSystemSettings({ allowRegister: value })
    ).allowRegister;
    message.success(value ? '已开放注册' : '已关闭注册');
  } catch (error) {
    message.error(errorText(error));
  } finally {
    systemBusy.value = false;
  }
}

async function cleanupLibrary(): Promise<void> {
  libraryBusy.value = true;
  let preview: { blobs: number; bytes: number };
  try {
    preview = await tasksApi.cleanupPreview();
  } catch (error) {
    message.error(errorText(error));
    return;
  } finally {
    libraryBusy.value = false;
  }

  const summary =
    preview.blobs > 0
      ? `当前可清理的未使用文件 ${preview.blobs} 个，共 ${formatBytes(preview.bytes)}。`
      : '当前没有可清理的未使用文件。';
  dialog.warning({
    title: '清理未使用的文件',
    content: `${summary}清理会把不再被使用的文件移到临时目录，而不是直接删除；待清理文件会保留 ${libraryTrashDays.value} 天，到期后自动永久删除，也可以提前用「彻底删除待清理文件」手动删除。仍被聊天、音乐、壁纸、图床、头像、书签使用的内容不会移动。平时删除内容不会删除文件，之后重新上传相同文件时无需再传一遍。同时会立即清理已无引用的文件草稿和历史版本正文文件，这些正文会直接删除、无法恢复；当前仍在使用的草稿和历史版本不受影响。`,
    positiveText: '开始清理',
    negativeText: '取消',
    onPositiveClick: async () => {
      libraryBusy.value = true;
      try {
        const { task } = await tasksApi.cleanupLibrary();
        taskStore.receive(task);
        message.success('已加入任务中心');
      } catch (error) {
        message.error(errorText(error));
      } finally {
        libraryBusy.value = false;
      }
    },
  });
}

function deleteLibraryTrash(): void {
  dialog.warning({
    title: '彻底删除待清理文件',
    content: `清理未使用的文件时移入临时目录的内容会被永久删除，无法恢复；待清理文件按「清理与保留」设置保留 ${libraryTrashDays.value} 天后也会自动永久删除，这里可以提前手动清理。请确认这些内容已经不再需要。`,
    positiveText: '确认删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      trashBusy.value = true;
      try {
        const { task } = await tasksApi.cleanupLibraryTrash();
        taskStore.receive(task);
        message.success('已加入任务中心');
      } catch (error) {
        message.error(errorText(error));
      } finally {
        trashBusy.value = false;
      }
    },
  });
}

function cleanupThumbnails(): void {
  if (thumbScopes.value.length === 0) {
    message.warning('请至少选择一个要清理的缩略图范围');
    return;
  }

  const labels = THUMB_SCOPE_OPTIONS.filter((item) => thumbScopes.value.includes(item.value))
    .map((item) => item.label)
    .join('、');

  dialog.warning({
    title: '清理缩略图',
    content: `将直接删除以下缩略图：${labels}。不影响原图/原文件，之后会按需重新生成。`,
    positiveText: '开始清理',
    negativeText: '取消',
    onPositiveClick: async () => {
      thumbBusy.value = true;
      try {
        const { task } = await tasksApi.cleanupThumbnails(thumbScopes.value);
        taskStore.receive(task);
        message.success('已加入任务中心');
      } catch (error) {
        message.error(errorText(error));
      } finally {
        thumbBusy.value = false;
      }
    },
  });
}

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let size = value;
  let index = 0;
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024;
    index += 1;
  }
  return `${size.toFixed(size >= 100 ? 0 : 1)} ${units[index]}`;
}

function toMb(bytes: number): number {
  return Math.round((bytes / 1024 / 1024) * 100) / 100;
}

function toBytes(mb: number): number {
  return Math.round(mb * 1024 * 1024);
}

function syncRuntimeLimits(config: AdminConfig): void {
  auth.setRuntimeLimits({
    bulk: config.limits.bulk,
    clipboardMaxMb: config.limits.clipboard.maxMb,
    notificationsMax: config.limits.notifications.max,
    tasksHistory: config.limits.tasks.history,
    sshHosts: config.limits.ssh.hosts,
    sshGroups: config.limits.ssh.groups,
    sshMaxTerminalSessionsPerUser: config.ssh.maxTerminalSessionsPerUser,
    sshTerminalHeartbeatIntervalSeconds: config.ssh.terminalHeartbeatIntervalSeconds,
    avatarMaxBytes: config.uploads.avatar,
    musicCoverMaxBytes: config.uploads.musicCover,
  });
}

function applyUploadsConfig(config: AdminConfig): void {
  const raw: Partial<Record<UploadsSizeKey, number>> = {};
  for (const key of UPLOADS_SIZE_KEYS) {
    raw[key] = config.uploads[key];
    configForm.value.uploads[key] = toMb(config.uploads[key]);
  }
  configForm.value.uploads.maxSessionsPerUser = config.uploads.maxSessionsPerUser;
  configForm.value.uploads.maxStagingBytesPerUser = toMb(config.uploads.maxStagingBytesPerUser);
  configForm.value.uploads.maxStagingBytesTotal = toMb(config.uploads.maxStagingBytesTotal);
  configForm.value.uploads.minFreeDiskBytes = toMb(config.uploads.minFreeDiskBytes);
  configForm.value.uploads.maxSessionLifetimeHours = config.uploads.maxSessionLifetimeHours;
  uploadsRawBytes.value = raw;
}

function applySessionsConfig(config: AdminConfig): void {
  configForm.value.sessionDays = config.sessions.ttlDays;
  configForm.value.sessionMaxPerUser = config.sessions.maxPerUser;
  configForm.value.sessionMaxLifetimeDays = config.sessions.maxLifetimeDays;
  configForm.value.sessionTokenMaxPerUser = config.sessions.tokenMaxPerUser;
  configForm.value.loginWindowMinutes = config.security.loginWindowMinutes;
  configForm.value.loginMaxAttempts = config.security.loginMaxAttempts;
  configForm.value.loginCaptchaEnabled = config.security.loginCaptchaEnabled;
  configForm.value.loginCaptchaThreshold = config.security.loginCaptchaThreshold;
  configForm.value.loginCaptchaWindowMinutes = config.security.loginCaptchaWindowMinutes;
  configForm.value.loginCaptchaDurationMinutes = config.security.loginCaptchaDurationMinutes;
  configForm.value.captchaTtlSeconds = config.security.captchaTtlSeconds;
}

function applySharesConfig(config: AdminConfig): void {
  configForm.value.shareMonthlyLimit = config.shares.monthlyLimit;
}

function applyLogsConfig(config: AdminConfig): void {
  configForm.value.logRetentionDays = config.logs.retentionDays;
  configForm.value.logMaxFileMb = config.logs.maxFileMb;
}

function applyForwardConfig(config: AdminConfig): void {
  configForm.value.forwardRetries = config.notifications.forwardRetries;
  configForm.value.forwardTimeoutSeconds = config.notifications.forwardTimeoutSeconds;
  configForm.value.chatQuietMs = config.notifications.chatQuietMs;
  configForm.value.chatMaxWaitMs = config.notifications.chatMaxWaitMs;
  configForm.value.forwardMaxActive = config.notifications.maxActive;
  configForm.value.forwardMaxActivePerUser = config.notifications.maxActivePerUser;
}

function applySSHConfig(config: AdminConfig): void {
  configForm.value.ssh = structuredClone(config.ssh);
}

function applyOperationsConfig(config: AdminConfig): void {
  configForm.value.operations = structuredClone(config.operations);
}

function applyFilesConfig(config: AdminConfig): void {
  configForm.value.allowConfigDir = config.files.allowConfigDir;
  configForm.value.filesRevisionMaxCount = config.files.revisionMaxCount;
  configForm.value.filesRevisionMaxFileMb = config.files.revisionMaxFileMb;
  configForm.value.filesRevisionMaxUserMb = config.files.revisionMaxUserMb;
  configForm.value.offlineDownloadTimeoutSeconds = config.files.offlineDownloadTimeoutSeconds;
}

function applyCustomCodeConfig(config: AdminConfig): void {
  configForm.value.customHead = config.customHead;
  configForm.value.customBody = config.customBody;
}

function applyLimitsSubsection(config: AdminConfig, section: ConfigSectionKey): void {
  const next = config.limits;
  switch (section) {
    case 'limitsNotes':
      configForm.value.limits.notes = structuredClone(next.notes);
      break;
    case 'limitsBookmarks':
      configForm.value.limits.bookmarks = structuredClone(next.bookmarks);
      break;
    case 'limitsMedia':
      configForm.value.limits.images = structuredClone(next.images);
      configForm.value.limits.wallpapers = structuredClone(next.wallpapers);
      configForm.value.limits.music = structuredClone(next.music);
      break;
    case 'limitsReminders':
      configForm.value.limits.reminders = structuredClone(next.reminders);
      break;
    case 'limitsSSH':
      configForm.value.limits.ssh = structuredClone(next.ssh);
      break;
    case 'limitsChat':
      configForm.value.limits.chat = structuredClone(next.chat);
      configForm.value.limits.friends = structuredClone(next.friends);
      break;
    case 'limitsSearch':
      configForm.value.limits.search = structuredClone(next.search);
      break;
    case 'limitsFiles':
      configForm.value.limits.files = structuredClone(next.files);
      break;
    case 'limitsSharing':
      configForm.value.limits.shares = structuredClone(next.shares);
      configForm.value.limits.clipboard = structuredClone(next.clipboard);
      break;
    case 'limitsNotify':
      configForm.value.limits.notifications = structuredClone(next.notifications);
      configForm.value.limits.tasks = structuredClone(next.tasks);
      break;
    case 'limitsGeneral':
      configForm.value.limits.pageSize = next.pageSize;
      configForm.value.limits.bulk = next.bulk;
      break;
  }
}

function applyAdminConfig(config: AdminConfig): void {
  adminConfig.value = config;
  applyUploadsConfig(config);
  applySessionsConfig(config);
  applySharesConfig(config);
  applyLogsConfig(config);
  applyForwardConfig(config);
  applyFilesConfig(config);
  configForm.value.retention = structuredClone(config.retention);
  configForm.value.bookmarks = structuredClone(config.bookmarks);
  configForm.value.chat = structuredClone(config.chat);
  applySSHConfig(config);
  applyOperationsConfig(config);
  configForm.value.limits = structuredClone(config.limits);
  configForm.value.rateLimits = structuredClone(config.rateLimits);
  applyCustomCodeConfig(config);
  syncRuntimeLimits(config);
}

function applyConfigSection(config: AdminConfig, section: ConfigSectionKey): void {
  adminConfig.value = config;
  switch (section) {
    case 'uploads':
      applyUploadsConfig(config);
      break;
    case 'sessions':
      applySessionsConfig(config);
      break;
    case 'shares':
      applySharesConfig(config);
      break;
    case 'logs':
      applyLogsConfig(config);
      break;
    case 'forward':
      applyForwardConfig(config);
      break;
    case 'retention':
      configForm.value.retention = structuredClone(config.retention);
      break;
    case 'limitsNotes':
    case 'limitsBookmarks':
    case 'limitsMedia':
    case 'limitsReminders':
    case 'limitsSSH':
    case 'limitsChat':
    case 'limitsSearch':
    case 'limitsFiles':
    case 'limitsSharing':
    case 'limitsNotify':
    case 'limitsGeneral':
      applyLimitsSubsection(config, section);
      break;
    case 'rateLimits':
      configForm.value.rateLimits = structuredClone(config.rateLimits);
      break;
    case 'bookmarks':
      configForm.value.bookmarks = structuredClone(config.bookmarks);
      break;
    case 'chat':
      configForm.value.chat = structuredClone(config.chat);
      break;
    case 'ssh':
      applySSHConfig(config);
      break;
    case 'operations':
      applyOperationsConfig(config);
      break;
    case 'files':
      applyFilesConfig(config);
      break;
    case 'customCode':
      applyCustomCodeConfig(config);
      break;
  }
  syncRuntimeLimits(config);
}

function uploadsPayload(): AdminConfig['uploads'] {
  const raw = uploadsRawBytes.value;
  const src = configForm.value.uploads;
  const out = {
    maxSessionsPerUser: src.maxSessionsPerUser,
    maxStagingBytesPerUser: toBytes(src.maxStagingBytesPerUser),
    maxStagingBytesTotal: toBytes(src.maxStagingBytesTotal),
    minFreeDiskBytes: toBytes(src.minFreeDiskBytes),
    maxSessionLifetimeHours: src.maxSessionLifetimeHours,
  } as AdminConfig['uploads'];
  for (const key of UPLOADS_SIZE_KEYS) {
    const value = src[key];
    const original = raw[key];
    // 未改动的字段沿用服务端原始字节数，避免 MB 显示取整后被再次保存时丢精度。
    out[key] = original !== undefined && toMb(original) === value ? original : toBytes(value);
  }
  return out;
}

function configSectionPatch(section: ConfigSectionKey): AdminConfigPatch {
  switch (section) {
    case 'uploads':
      return { uploads: uploadsPayload() };
    case 'sessions':
      return {
        sessions: {
          ttlDays: configForm.value.sessionDays,
          maxPerUser: configForm.value.sessionMaxPerUser,
          maxLifetimeDays: configForm.value.sessionMaxLifetimeDays,
          tokenMaxPerUser: configForm.value.sessionTokenMaxPerUser,
        },
        security: {
          loginWindowMinutes: configForm.value.loginWindowMinutes,
          loginMaxAttempts: configForm.value.loginMaxAttempts,
          loginCaptchaEnabled: configForm.value.loginCaptchaEnabled,
          loginCaptchaThreshold: configForm.value.loginCaptchaThreshold,
          loginCaptchaWindowMinutes: configForm.value.loginCaptchaWindowMinutes,
          loginCaptchaDurationMinutes: configForm.value.loginCaptchaDurationMinutes,
          captchaTtlSeconds: configForm.value.captchaTtlSeconds,
        },
      };
    case 'shares':
      return { shares: { monthlyLimit: configForm.value.shareMonthlyLimit } };
    case 'logs':
      return {
        logs: {
          retentionDays: configForm.value.logRetentionDays,
          maxFileMb: configForm.value.logMaxFileMb,
        },
      };
    case 'forward':
      return {
        notifications: {
          forwardRetries: configForm.value.forwardRetries,
          forwardTimeoutSeconds: configForm.value.forwardTimeoutSeconds,
          chatQuietMs: configForm.value.chatQuietMs,
          chatMaxWaitMs: configForm.value.chatMaxWaitMs,
          maxActive: configForm.value.forwardMaxActive,
          maxActivePerUser: configForm.value.forwardMaxActivePerUser,
        },
      };
    case 'retention':
      return { retention: structuredClone(configForm.value.retention) };
    case 'limitsNotes':
      return { limits: { notes: structuredClone(configForm.value.limits.notes) } };
    case 'limitsBookmarks':
      return { limits: { bookmarks: structuredClone(configForm.value.limits.bookmarks) } };
    case 'limitsMedia':
      return {
        limits: {
          images: structuredClone(configForm.value.limits.images),
          wallpapers: structuredClone(configForm.value.limits.wallpapers),
          music: structuredClone(configForm.value.limits.music),
        },
      };
    case 'limitsReminders':
      return { limits: { reminders: structuredClone(configForm.value.limits.reminders) } };
    case 'limitsSSH':
      return { limits: { ssh: structuredClone(configForm.value.limits.ssh) } };
    case 'limitsChat':
      return {
        limits: {
          chat: structuredClone(configForm.value.limits.chat),
          friends: structuredClone(configForm.value.limits.friends),
        },
      };
    case 'limitsSearch':
      return { limits: { search: structuredClone(configForm.value.limits.search) } };
    case 'limitsFiles':
      return { limits: { files: structuredClone(configForm.value.limits.files) } };
    case 'limitsSharing':
      return {
        limits: {
          shares: structuredClone(configForm.value.limits.shares),
          clipboard: structuredClone(configForm.value.limits.clipboard),
        },
      };
    case 'limitsNotify':
      return {
        limits: {
          notifications: structuredClone(configForm.value.limits.notifications),
          tasks: structuredClone(configForm.value.limits.tasks),
        },
      };
    case 'limitsGeneral':
      return {
        limits: {
          pageSize: configForm.value.limits.pageSize,
          bulk: configForm.value.limits.bulk,
        },
      };
    case 'rateLimits':
      return { rateLimits: structuredClone(configForm.value.rateLimits) };
    case 'bookmarks':
      return { bookmarks: structuredClone(configForm.value.bookmarks) };
    case 'chat':
      return { chat: structuredClone(configForm.value.chat) };
    case 'ssh':
      return { ssh: structuredClone(configForm.value.ssh) };
    case 'operations':
      return { operations: structuredClone(configForm.value.operations) };
    case 'files':
      return {
        files: {
          allowConfigDir: configForm.value.allowConfigDir,
          revisionMaxCount: configForm.value.filesRevisionMaxCount,
          revisionMaxFileMb: configForm.value.filesRevisionMaxFileMb,
          revisionMaxUserMb: configForm.value.filesRevisionMaxUserMb,
          offlineDownloadTimeoutSeconds: configForm.value.offlineDownloadTimeoutSeconds,
        },
      };
    case 'customCode':
      return {
        customHead: configForm.value.customHead,
        customBody: configForm.value.customBody,
      };
  }
}

function isConfigSectionSaving(section: ConfigSectionKey): boolean {
  return Boolean(configSaving.value[section]);
}

function configSectionDisabled(section: ConfigSectionKey): boolean {
  return configLoading.value || !adminConfig.value || isConfigSectionSaving(section);
}

async function loadAdminConfig(): Promise<void> {
  configLoading.value = true;
  try {
    applyAdminConfig(await adminApi.config());
  } catch (error) {
    message.error(errorText(error));
  } finally {
    configLoading.value = false;
  }
}

async function saveConfigSection(section: ConfigSectionKey, label: string): Promise<void> {
  if (configLoading.value || !adminConfig.value) {
    message.warning('系统配置尚未加载完成，请稍后再试');
    return;
  }
  if (isConfigSectionSaving(section)) return;
  configSaving.value[section] = true;
  try {
    const updated = await adminApi.updateConfig(configSectionPatch(section));
    applyConfigSection(updated, section);
    message.success(`${label}已保存`);
  } catch (error) {
    message.error(errorText(error));
  } finally {
    delete configSaving.value[section];
  }
}

function rotateSecretKey(): void {
  dialog.warning({
    title: '轮换敏感字段加密密钥',
    content:
      '会生成新密钥并重新加密所有已保存的 SSH 凭据和 Subsonic 密码。操作期间请不要关闭服务；建议先备份数据目录。',
    positiveText: '开始轮换',
    negativeText: '取消',
    onPositiveClick: async () => {
      secretRotating.value = true;
      try {
        const result = await adminApi.rotateSecretKey();
        message.success(`密钥已轮换为 ${result.keyId}，重新加密 ${result.reencrypted} 条凭据`);
        await loadAdminConfig();
      } catch (error) {
        message.error(errorText(error));
      } finally {
        secretRotating.value = false;
      }
    },
  });
}

function vacuumDatabase(): void {
  dialog.warning({
    title: '整理存储空间',
    content:
      '整理会重新组织数据文件并回收已删除内容占用的空间，执行期间会短暂占用系统资源，请勿关闭服务。',
    positiveText: '开始整理',
    negativeText: '取消',
    onPositiveClick: async () => {
      vacuumBusy.value = true;
      try {
        const result = await adminApi.vacuum();
        const freed = result.freedBytes > 0 ? `，释放 ${formatBytes(result.freedBytes)}` : '';
        message.success(`整理完成${freed}`);
      } catch (error) {
        message.error(errorText(error));
      } finally {
        vacuumBusy.value = false;
      }
    },
  });
}

function initial(name: string | undefined): string {
  return (name?.trim()[0] ?? '?').toUpperCase();
}

/** 头像地址存在且没有加载失败时才显示图片，否则回退到首字色块 */
function showAvatar(url: string | null | undefined): boolean {
  return Boolean(url) && !imageFailed(url);
}
</script>

<template>
  <div ref="rootRef" class="settings-app">
    <aside class="tabs">
      <button
        v-for="item in visibleTabs"
        :key="item.key"
        class="tab"
        :class="{ active: tab === item.key }"
        :title="item.label"
        :aria-label="item.label"
        @click="tab = item.key"
      >
        <component :is="item.icon" />
        <span>{{ item.label }}</span>
      </button>

      <footer class="tabs-foot">
        <span>
          {{
            auth.user?.role === 'superadmin'
              ? '超级管理员'
              : auth.user?.role === 'admin'
                ? '管理员'
                : '成员'
          }}</span
        >
      </footer>
    </aside>

    <main class="content" :class="{ 'admin-content': tab === 'admin' }">
      <!-- 资料 -->
      <section v-if="tab === 'profile'" class="panel">
        <header class="panel-head">
          <h2>个人资料</h2>
          <p>用户名和头像会展示在聊天和桌面里。</p>
        </header>

        <div class="avatar-row">
          <div
            class="avatar"
            :class="{
              empty: !showAvatar(auth.user?.avatar),
              clickable: showAvatar(auth.user?.avatar),
              'h-avatar-transparent': showAvatar(auth.user?.avatar),
            }"
            :title="showAvatar(auth.user?.avatar) ? '点击预览头像' : undefined"
            @click="openAvatarPreview"
          >
            <img
              v-if="showAvatar(auth.user?.avatar)"
              :src="auth.user?.avatar"
              alt="头像"
              loading="lazy"
              decoding="async"
              @error="markImageFailed(auth.user?.avatar)"
            />
            <span v-else>{{ initial(auth.user?.username) }}</span>
          </div>
          <div class="avatar-actions">
            <div class="avatar-buttons">
              <NButton
                size="small"
                type="primary"
                secondary
                :loading="avatarBusy"
                @click="avatarInput?.click()"
              >
                <template #icon><IconUpload /></template>
                {{ auth.user?.avatar ? '更换头像' : '上传头像' }}
              </NButton>
              <NButton
                v-if="auth.user?.avatar"
                size="small"
                type="error"
                quaternary
                :disabled="avatarBusy"
                @click="removeAvatar"
              >
                <template #icon><IconTrash2 /></template>
                删除头像
              </NButton>
            </div>
            <p class="tip">支持 PNG / JPG / WebP / GIF / BMP，最大 {{ avatarLimitText }}</p>
          </div>
          <input ref="avatarInput" type="file" accept="image/*" hidden @change="onAvatarChange" />
        </div>

        <div class="grid">
          <FormField label="用户名"
            ><NInput v-model:value="profile.username" placeholder="字母、数字、下划线，2-32 位" />
          </FormField>
          <FormField label="昵称"
            ><NInput v-model:value="profile.displayName" placeholder="显示名称" />
          </FormField>
        </div>

        <div class="actions">
          <NButton type="primary" :loading="profileSaving" @click="saveProfile">保存资料</NButton>
        </div>
      </section>

      <!-- 安全 -->
      <section v-else-if="tab === 'security'" class="panel">
        <header class="panel-head">
          <h2>账号安全</h2>
          <p>修改密码、两步验证和免密登录。</p>
        </header>

        <article class="block">
          <h3>修改密码</h3>
          <div class="grid">
            <FormField label="当前密码"
              ><NInput
                v-model:value="passwordForm.current"
                type="password"
                show-password-on="click"
                placeholder="当前密码"
              />
            </FormField>
            <FormField label="新密码"
              ><NInput
                v-model:value="passwordForm.next"
                type="password"
                show-password-on="click"
                placeholder="6-128 位"
              />
            </FormField>
            <FormField label="确认新密码"
              ><NInput
                v-model:value="passwordForm.confirm"
                type="password"
                show-password-on="click"
                placeholder="再输入一次"
              />
            </FormField>
          </div>
          <div class="actions">
            <NButton size="small" :loading="passwordBusy" @click="changePassword">
              修改密码
            </NButton>
          </div>
        </article>

        <article class="block">
          <div class="block-head">
            <h3>两步验证</h3>
            <span class="badge" :class="{ on: auth.user?.twoFactorEnabled }">
              {{ auth.user?.twoFactorEnabled ? '已开启' : '未开启' }}
            </span>
          </div>

          <template v-if="auth.user?.twoFactorEnabled">
            <div v-if="twofa.recoveryCodes.length" class="twofa-codes">
              <div class="twofa-codes-head">
                <strong>恢复码（仅显示这一次）</strong>
                <NButton size="tiny" @click="copyRecoveryCodes">
                  <template #icon><IconCopy /></template>
                  复制全部
                </NButton>
              </div>
              <p>
                请离线保存以下恢复码。每个恢复码只能使用一次，可在丢失验证器时用于登录或关闭两步验证。
              </p>
              <div class="twofa-codes-grid">
                <code v-for="item in twofa.recoveryCodes" :key="item">{{ item }}</code>
              </div>
              <div>
                <NButton size="tiny" @click="dismissRecoveryCodes">我已保存</NButton>
              </div>
            </div>

            <p class="block-tip">
              关闭需要同时验证当前密码与 6 位动态码或一个恢复码；开启或关闭后，其它设备会退出登录。
            </p>
            <div class="inline">
              <NInput
                v-model:value="twofa.disablePassword"
                type="password"
                show-password-on="click"
                placeholder="当前密码"
                style="width: 10rem"
              />
              <NInput
                v-model:value="twofa.disableCode"
                maxlength="32"
                placeholder="6 位动态码或恢复码"
                style="width: 12rem"
              />
              <NButton size="small" type="error" :loading="twofa.busy" @click="disableTwoFactor">
                关闭两步验证
              </NButton>
            </div>

            <div class="twofa-recovery-status">
              <span>剩余恢复码：{{ twofa.remaining ?? '—' }} 个</span>
              <NButton size="tiny" @click="toggleRegenerateForm">
                {{ twofa.regenOpen ? '收起' : '重新生成恢复码' }}
              </NButton>
            </div>
            <div v-if="twofa.regenOpen" class="inline">
              <NInput
                v-model:value="twofa.regenPassword"
                type="password"
                show-password-on="click"
                placeholder="当前密码"
                style="width: 10rem"
              />
              <NInput
                v-model:value="twofa.regenCode"
                maxlength="32"
                placeholder="6 位动态码或恢复码"
                style="width: 12rem"
              />
              <NButton
                size="small"
                :loading="twofa.regenBusy"
                @click="regenerateRecoveryCodes"
              >
                确认重新生成
              </NButton>
            </div>
          </template>

          <template v-else-if="twofa.setup">
            <div class="twofa-setup">
              <img :src="twofa.setup.qrDataUrl" alt="两步验证二维码" />
              <div class="twofa-info">
                <p>用身份验证器扫描二维码，或手动输入密钥：</p>
                <code class="secret" @click="copySecret">{{ twofa.setup.secret }}</code>
                <div class="inline">
                  <NInput
                    v-model:value="twofa.code"
                    maxlength="6"
                    placeholder="6 位验证码"
                    style="width: 10rem"
                  />
                  <NButton
                    size="small"
                    type="primary"
                    :loading="twofa.busy"
                    @click="enableTwoFactor"
                  >
                    <template #icon><IconCheck /></template>
                    确认开启
                  </NButton>
                </div>
              </div>
            </div>
          </template>

          <template v-else>
            <p class="block-tip">
              开启后，登录时需要额外输入身份验证器里的 6 位动态码；生成密钥前需验证当前密码。
            </p>
            <div class="inline">
              <NInput
                v-model:value="twofa.password"
                type="password"
                show-password-on="click"
                placeholder="当前密码"
                style="width: 10rem"
              />
              <NButton size="small" :loading="twofa.busy" @click="setupTwoFactor">
                <template #icon><IconShieldCheck /></template>
                开启两步验证
              </NButton>
            </div>
          </template>
        </article>

        <article class="block">
          <div class="block-head">
            <h3>免密登录</h3>
            <NSwitch
              :value="auth.user?.allowRemoteLogin ?? true"
              @update:value="toggleRemoteLogin"
            />
          </div>
          <p class="block-tip">
            开启后，未登录设备输入用户名即可发起登录请求，登录页会显示 2 位数字；已登录设备收到 3
            个候选数字，选中相同的数字即可批准，2 分钟内有效。
          </p>
        </article>

        <article class="block">
          <div class="block-head">
            <h3><IconMusic class="block-icon" />Subsonic 音乐服务</h3>
            <NSwitch
              v-if="subsonic?.hasPassword"
              :value="subsonic.enabled"
              :loading="subsonicBusy"
              @update:value="toggleSubsonic"
            />
            <span v-else class="badge">未启用</span>
          </div>
          <p class="block-tip">
            让 Symfonium、Ultrasonic、Feishin 等 Subsonic 客户端连接 Haven 音乐库。
            密码只在生成时显示一次，忘记后需要重新生成。
          </p>

          <p v-if="subsonicLoading" class="block-tip">加载中…</p>
          <template v-else-if="!subsonic?.hasPassword">
            <NButton
              size="small"
              type="primary"
              :loading="subsonicBusy"
              @click="rotateSubsonicPassword()"
            >
              生成 Subsonic 密码
            </NButton>
          </template>
          <template v-else>
            <div class="grid">
              <FormField label="服务器地址（基础）">
                <code class="secret" @click="copySubsonicServer">{{ subsonicBase }}</code>
              </FormField>
              <FormField label="完整接口地址">
                <code class="secret" @click="copySubsonicRest">{{ subsonicRest }}</code>
              </FormField>
              <FormField label="用户名">
                <code class="secret">{{ subsonic.username }}</code>
              </FormField>
            </div>
            <p class="block-tip">
              大多数客户端填「基础地址」会自动追加
              /rest；如果客户端要求完整地址，填「完整接口地址」。
            </p>

            <div v-if="subsonicPassword" class="inline">
              <NInput :value="subsonicPassword" readonly style="max-width: 22rem" />
              <NButton size="small" @click="copySubsonicPassword">复制密码</NButton>
            </div>

            <div class="actions">
              <NButton size="small" :loading="subsonicBusy" @click="rotateSubsonicPassword()">
                重新生成密码
              </NButton>
              <NButton
                size="small"
                type="error"
                quaternary
                :loading="subsonicBusy"
                @click="removeSubsonic"
              >
                删除凭据
              </NButton>
            </div>
          </template>
        </article>

        <article class="block">
          <div class="block-head">
            <h3>登录设备</h3>
            <span class="badge">{{ sessions.length }} 台</span>
          </div>
          <p class="block-tip">
            查看当前账号在哪些设备上保持登录；超出管理员设置的设备上限或有效期后需要重新登录。
          </p>

          <p v-if="sessionsLoading" class="block-tip">加载中…</p>
          <template v-else>
            <SelectionBar
              v-if="selectedSessionIds.size > 0"
              :count="selectedSessionIds.size"
              unit="台"
              :all-selected="allSessionsSelected"
              @toggle-all="toggleAllSessions"
              @clear="clearSessionSelection"
            >
              <NButton size="tiny" :loading="sessionsBusy" @click="revokeSelectedSessions">
                退出设备
              </NButton>
            </SelectionBar>

            <VirtualList
              class="session-list"
              data-long-press-always
              :data-long-press-select="selectedSessionIds.size > 0 ? '' : undefined"
              padding-right="0.75rem"
              :items="pagedSessions"
              :item-size="sessionRowSize"
              item-resizable
              :height="sessionListHeight"
              :min-height="sessionListMinHeight"
              :max-height="sessionListMaxHeight"
              key-field="id"
              :padding-bottom="SESSION_LIST_PADDING"
            >
              <template #default="{ item }">
                <div
                  class="session-row"
                  :class="{ current: item.current, selected: selectedSessionIds.has(item.id) }"
                  v-long-press="() => onSessionLongPress(item)"
                  @click="onSessionRowClick(item, $event)"
                >
                  <span
                    v-if="!item.current"
                    class="session-check-wrap"
                    @click.capture="onSessionCheckClick(item.id, $event)"
                  >
                    <NCheckbox
                      :checked="selectedSessionIds.has(item.id)"
                      @update:checked="toggleSession(item.id)"
                    />
                  </span>
                  <span v-else class="session-check-placeholder" />
                  <span class="session-icon">
                    <IconSmartphone v-if="item.mobile" />
                    <IconMonitor v-else />
                  </span>
                  <div class="session-main">
                    <div class="session-title">
                      <span>{{ item.device }}</span>
                      <span v-if="item.current" class="badge on">当前设备</span>
                    </div>
                    <span class="session-meta">
                      {{ item.ip }} · 最后活跃：{{ formatSessionTime(item.lastSeenAt) }}
                    </span>
                  </div>
                  <NButton
                    v-if="!item.current"
                    size="tiny"
                    :loading="sessionsBusy"
                    @click="revokeSession(item)"
                  >
                    退出
                  </NButton>
                </div>
              </template>
            </VirtualList>
          </template>

          <div class="actions">
            <NButton size="small" quaternary :loading="sessionsLoading" @click="loadSessions">
              刷新
            </NButton>
            <NButton v-if="otherSessions.length > 0" size="small" @click="revokeOtherSessions">
              退出其他所有设备
            </NButton>
          </div>
        </article>

        <article class="block">
          <div class="block-head">
            <h3><IconKey class="block-icon" />访问 Token</h3>
            <span class="badge">{{ tokens.length }} / {{ tokensMax }} 个</span>
          </div>
          <p class="block-tip">
            供 AI 或脚本调用 Haven 接口，独立于浏览器登录状态；权限范围：笔记查询 / 笔记新增 /
            书签查询 / 书签新增 / 待办查询 / 待办新增，不能修改或删除数据。明文只在创建时显示一次。
          </p>

          <p v-if="tokensLoading" class="block-tip">加载中…</p>
          <template v-else>
            <p v-if="tokens.length === 0" class="block-tip">还没有访问 Token。</p>
            <template v-else>
              <SelectionBar
                v-if="selectedTokenIds.size > 0"
                :count="selectedTokenIds.size"
                unit="个"
                :all-selected="allTokensSelected"
                @toggle-all="toggleAllTokens"
                @clear="clearTokenSelection"
              >
                <NButton size="tiny" :loading="tokensBusy" @click="revokeSelectedTokens">
                  撤销
                </NButton>
              </SelectionBar>

              <VirtualList
                class="session-list"
                data-long-press-always
                :data-long-press-select="selectedTokenIds.size > 0 ? '' : undefined"
                padding-right="0.75rem"
                :items="tokens"
                :item-size="tokenRowSize"
                item-resizable
                :height="tokenListHeight"
                :min-height="tokenListMinHeight"
                :max-height="tokenListMaxHeight"
                key-field="id"
                :padding-bottom="TOKEN_LIST_PADDING"
              >
                <template #default="{ item }">
                  <div
                    class="session-row token-row"
                    :class="{ expired: item.expired, selected: selectedTokenIds.has(item.id) }"
                    v-long-press="() => onTokenLongPress(item)"
                    @click="onTokenRowClick(item, $event)"
                  >
                    <span
                      class="session-check-wrap"
                      @click.capture="onTokenCheckClick(item.id, $event)"
                    >
                      <NCheckbox
                        :checked="selectedTokenIds.has(item.id)"
                        @update:checked="toggleToken(item.id)"
                      />
                    </span>
                    <span class="session-icon"><IconKey /></span>
                    <div class="session-main">
                      <div class="session-title">
                        <span>{{ item.name }}</span>
                        <span v-if="item.expired" class="badge">已过期</span>
                      </div>
                      <span class="session-meta">
                        <code class="token-prefix">{{ item.prefix }}…</code> · 最近使用：{{
                          formatTokenLastUsed(item.lastUsedAt)
                        }}
                      </span>
                      <span class="session-meta">
                        创建：{{ formatTokenExpiry(item.createdAt) }} · 过期：{{
                          formatTokenExpiry(item.expiresAt)
                        }}
                      </span>
                    </div>
                    <NButton size="tiny" :loading="tokensBusy" @click="revokeToken(item)">
                      撤销
                    </NButton>
                  </div>
                </template>
              </VirtualList>
            </template>
          </template>

          <div class="actions">
            <NButton
              size="small"
              type="primary"
              :disabled="tokens.length >= tokensMax"
              @click="openCreateToken"
            >
              新建 Token
            </NButton>
            <NButton size="small" quaternary :loading="tokensLoading" @click="loadTokens">
              刷新
            </NButton>
            <NButton
              v-if="tokens.length > 0"
              size="small"
              type="error"
              quaternary
              :loading="tokensBusy"
              @click="revokeAllTokens"
            >
              清空全部
            </NButton>
          </div>
        </article>

        <article class="block danger-zone">
          <div class="block-head">
            <h3>注销账号</h3>
          </div>
          <p class="block-tip">
            永久删除你的账号，以及聊天、笔记、文件管理目录、书签等全部数据。此操作不可恢复。
          </p>
          <div class="actions">
            <NButton size="small" type="error" ghost @click="openDeleteAccount">注销账号</NButton>
          </div>
        </article>
      </section>

      <!-- 桌面 -->
      <section v-else-if="tab === 'desktop'" class="panel">
        <header class="panel-head">
          <h2>桌面与任务栏</h2>
          <p>选择要固定在任务栏的应用，固定后可以从任务栏直接打开。</p>
        </header>
        <div class="pin-list">
          <div v-for="app in desktopApps" :key="app.key" class="pin-row">
            <span class="pin-glyph"><component :is="app.icon" /></span>
            <span class="pin-main">
              <span class="pin-name">{{ app.title }}</span>
              <span class="pin-meta">
                {{ app.shortcut ? `快捷键 ${app.shortcut.toUpperCase()}` : '无快捷键' }}
              </span>
            </span>
            <NSwitch
              :value="uiSettings.isPinned(app.key)"
              :disabled="
                !uiSettings.isPinned(app.key) && uiSettings.pinnedApps.length >= MAX_PINNED_APPS
              "
              @update:value="toggleTaskbarPin(app.key)"
            />
          </div>
        </div>
        <p class="pin-hint">
          已固定 {{ uiSettings.pinnedApps.length }} / {{ MAX_PINNED_APPS }} 个应用
        </p>

        <article class="block">
          <div class="block-head">
            <h3>保持常亮与连接</h3>
            <NSwitch :value="uiSettings.keepAwake" @update:value="uiSettings.setKeepAwake" />
          </div>
          <p class="block-tip">
            开启后会申请屏幕常亮，让页面保持在前台；Haven 平时也会每 25 秒与服务器确认一次连接，
            链路假死会自动重连。只对当前浏览器生效，笔记本和手机开启后会略微增加耗电。
          </p>
          <p class="block-tip">
            屏幕常亮：{{ uiSettings.keepAwake ? keepAwakeLabel : '未开启' }} · 服务器连接：{{
              realtimeLabel
            }}
            <template v-if="uiSettings.keepAwake && !wakeLockSupported">
              （当前浏览器不支持 Wake Lock，将使用兼容模式）
            </template>
          </p>
          <div class="actions">
            <NButton
              size="small"
              :disabled="realtime.status === 'open'"
              @click="realtime.connect()"
            >
              重新连接
            </NButton>
          </div>
        </article>

        <article class="block">
          <div class="block-head">
            <h3>安装到桌面</h3>
          </div>
          <p class="block-tip">
            把 Haven 安装成独立应用，从桌面或开始菜单直接打开，窗口里没有浏览器地址栏。
          </p>
          <div class="actions">
            <NButton size="small" :disabled="isInstalled" @click="installApp">
              {{ installLabel }}
            </NButton>
          </div>
        </article>

        <article class="block">
          <div class="block-head">
            <h3>欢迎页与快捷键</h3>
          </div>
          <p class="block-tip">
            查看 Haven 的功能介绍、应用快捷键、桌面手势和音乐操作说明，也可以按 H 直接打开。
          </p>
          <div class="actions">
            <NButton size="small" @click="openWelcome">打开欢迎页</NButton>
          </div>
        </article>
      </section>

      <!-- 通知与同步 -->
      <section v-else-if="tab === 'notify'" class="panel">
        <header class="panel-head">
          <h2>通知与同步</h2>
          <p>隐身、外部应用转发和外部通知收信。</p>
        </header>

        <p v-if="notifyLoading" class="block-tip">加载通知设置中…</p>

        <article class="row">
          <div>
            <h3>隐身</h3>
            <p class="block-tip">开启后别人看到你离线，但消息仍会正常送达。</p>
          </div>
          <NSwitch :value="auth.user?.stealth ?? false" @update:value="toggleStealth" />
        </article>

        <article class="block">
          <div class="block-head">
            <h3>转发到外部应用</h3>
            <NSwitch v-model:value="notify.forward.enabled" />
          </div>
          <p class="block-tip">
            按下面勾选的通知类型转发到外部应用；设置了勿扰的好友的聊天和上下线不会转发，也不会转发到自己的收信接口。勾选「外部收信通知」后，外部收信接口产生的通知也会按此规则再次转发。
          </p>

          <div class="grid">
            <FormField label="请求方法"
              ><Select v-model:value="notify.forward.method" :options="methodOptions" />
            </FormField>
            <FormField label="请求体类型"
              ><Select v-model:value="notify.forward.contentType" :options="contentTypeOptions" />
            </FormField>
          </div>

          <div class="field">
            <span>转发哪些通知</span>
            <NCheckboxGroup v-model:value="notify.forward.kinds">
              <div class="kind-grid">
                <NCheckbox
                  v-for="option in forwardKindOptions"
                  :key="option.value"
                  :value="option.value"
                  :label="option.label"
                />
              </div>
            </NCheckboxGroup>
          </div>

          <FormField label="接口地址"
            ><NInput
              v-model:value="notify.forward.url"
              placeholder="https://example.com/webhook?title={{title}}&text={{text}}"
            />
          </FormField>

          <FormField label="请求头（JSON 对象）"
            ><NInput
              v-model:value="notify.forward.headers"
              type="textarea"
              :autosize="{ minRows: 3, maxRows: 8 }"
              placeholder='{"Authorization":"Bearer xxx"}'
            />
          </FormField>

          <FormField label="请求体"
            ><NInput
              v-model:value="notify.forward.body"
              type="textarea"
              :autosize="{ minRows: 4, maxRows: 10 }"
              placeholder='{"title":"{{title}}","text":"{{text}}"}'
            />
          </FormField>

          <p class="block-tip">
            占位符：<code v-pre>{{ title }}</code
            >、<code v-pre>{{ text }}</code
            >、<code v-pre>{{ body }}</code
            >、<code v-pre>{{ event }}</code
            >、<code v-pre>{{ kind }}</code
            >、<code v-pre>{{ app }}</code
            >、<code v-pre>{{ time }}</code
            >、<code v-pre>{{ payload.peerId }}</code
            >。URL 里的占位符会自动编码；JSON 请求体会递归替换字符串值。
          </p>

          <div class="actions">
            <NButton size="small" type="primary" :loading="forwardSaving" @click="saveForwarding">
              保存转发设置
            </NButton>
            <NButton size="small" :loading="forwardTesting" @click="testForwarding">
              测试发送
            </NButton>
          </div>
        </article>

        <article class="block">
          <div class="block-head">
            <h3>接收外部通知</h3>
            <NSwitch v-model:value="notify.receive.enabled" />
          </div>
          <p class="block-tip">
            开启后，外部应用可以调用下面的地址，把 text 作为通知内容发送到本应用。
          </p>
          <FormField label="收信地址"
            ><div class="inline">
              <NInput :value="receiveUrl || '开启并保存后生成'" readonly />
              <NButton size="small" :disabled="!receiveUrl" @click="copyReceiveUrl">
                <template #icon><IconCopy /></template>
                复制
              </NButton>
              <NButton size="small" :loading="receiveRotating" @click="rotateReceiveToken">
                重新生成
              </NButton>
            </div>
          </FormField>
          <p class="block-tip">
            支持 GET / POST，参数
            <code>text</code
            >（必填）、<code>title</code>、<code>silent</code>。关闭后旧地址立即失效；请求会携带本实例的随机标记，避免本实例自己转发给自己形成循环。
          </p>
          <div class="actions">
            <NButton size="small" type="primary" :loading="receiveSaving" @click="saveReceive">
              保存收信设置
            </NButton>
          </div>
        </article>
      </section>

      <!-- 系统 / 管理控制台 -->
      <section v-else class="panel admin-panel">
        <div class="admin-tabs">
          <button
            v-for="item in visibleAdminTabs"
            :key="item.key"
            :class="{ active: adminTab === item.key }"
            @click="adminTab = item.key"
          >
            {{ item.label }}
          </button>
        </div>

        <div ref="adminBodyRef" class="admin-body">
          <AdminOverview v-if="adminTab === 'overview'" />
          <AdminUsers v-else-if="adminTab === 'users'" />
          <AdminLogs v-else-if="adminTab === 'logs'" />
          <AdminRuntime v-else-if="adminTab === 'runtime'" />
          <AdminPublicApi v-else-if="adminTab === 'api'" />

          <template v-else>
          <header class="panel-head">
            <h2>系统设置</h2>
            <p>仅管理员和超级管理员可见。</p>
          </header>

          <article class="row">
            <div>
              <h3>开放注册</h3>
              <p class="block-tip">关闭后登录页不再显示注册入口，接口也会拒绝新注册。</p>
            </div>
            <NSwitch
              :value="allowRegister"
              :loading="systemBusy"
              :disabled="!isSuper"
              @update:value="toggleRegister"
            />
          </article>

          <article class="block">
            <div class="block-head">
              <h3>动态配置</h3>
              <span v-if="configLoading" class="block-tip">加载中…</span>
            </div>
            <p class="block-tip">
              每个分区独立保存，互不影响；除「日志单文件」需要重启服务外，其余配置保存后立即对新请求或新数据生效。日志保留天数在下次日志清理时按新值执行。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>上传</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('uploads')"
                :disabled="configSectionDisabled('uploads')"
                @click="saveConfigSection('uploads', '上传配置')"
              >
                保存
              </NButton>
            </div>
            <h4 class="sub-title">各用途大小上限（MB）</h4>
            <div class="config-grid">
              <label class="field"
                ><span>文件管理器</span
                ><NInputNumber
                  v-model:value="configForm.uploads.fileManager"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>聊天图片</span
                ><NInputNumber
                  v-model:value="configForm.uploads.chatImage"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>聊天语音</span
                ><NInputNumber
                  v-model:value="configForm.uploads.chatVoice"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>聊天文件</span
                ><NInputNumber
                  v-model:value="configForm.uploads.chatFile"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>图床图片</span
                ><NInputNumber
                  v-model:value="configForm.uploads.imageHost"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>壁纸</span
                ><NInputNumber
                  v-model:value="configForm.uploads.wallpaper"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>头像</span
                ><NInputNumber
                  v-model:value="configForm.uploads.avatar"
                  :min="1"
                  :max="100"
              /></label>
              <label class="field"
                ><span>音乐</span
                ><NInputNumber
                  v-model:value="configForm.uploads.music"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>音乐封面</span
                ><NInputNumber
                  v-model:value="configForm.uploads.musicCover"
                  :min="1"
                  :max="100"
              /></label>
              <label class="field"
                ><span>音乐 MV</span
                ><NInputNumber
                  v-model:value="configForm.uploads.musicVideo"
                  :min="1"
                  :max="102400"
              /></label>
            </div>
            <h4 class="sub-title">分片与单文件限制</h4>
            <div class="config-grid">
              <label class="field"
                ><span>单文件最大大小（MB）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.maxFileSize"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>分片最小大小（MB）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.chunkMinSize"
                  :min="1"
                  :max="100"
              /></label>
              <label class="field"
                ><span>分片最大大小（MB）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.chunkMaxSize"
                  :min="1"
                  :max="1024"
              /></label>
            </div>
            <p class="block-tip">
              分片最大大小不能小于分片最小大小；单文件最大大小需不小于分片最大大小。
            </p>
            <h4 class="sub-title">暂存空间与上传会话</h4>
            <div class="config-grid">
              <label class="field"
                ><span>单用户同时上传会话数</span
                ><NInputNumber
                  v-model:value="configForm.uploads.maxSessionsPerUser"
                  :min="1"
                  :max="1000"
              /></label>
              <label class="field"
                ><span>单用户暂存上限（MB）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.maxStagingBytesPerUser"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>全局暂存上限（MB）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.maxStagingBytesTotal"
                  :min="1"
                  :max="1048576"
              /></label>
              <label class="field"
                ><span>磁盘最低剩余空间（MB）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.minFreeDiskBytes"
                  :min="0"
                  :max="1048576"
              /></label>
              <label class="field"
                ><span>单会话最长寿命（小时）</span
                ><NInputNumber
                  v-model:value="configForm.uploads.maxSessionLifetimeHours"
                  :min="1"
                  :max="720"
              /></label>
            </div>
            <p class="block-tip">
              未完成上传按声明文件大小预留暂存额度；全局暂存上限不能小于单用户上限。磁盘剩余空间低于下限时会拒绝新建和继续写入上传；会话超过最长寿命后即使继续续传也会被清理。磁盘最低剩余空间设为 0 表示不检查。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>会话与登录安全</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('sessions')"
                :disabled="configSectionDisabled('sessions')"
                @click="saveConfigSection('sessions', '会话与登录安全配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>会话有效期（天）</span
                ><NInputNumber v-model:value="configForm.sessionDays" :min="1" :max="365"
              /></label>
              <label class="field"
                ><span>登录设备上限（台）</span
                ><NInputNumber v-model:value="configForm.sessionMaxPerUser" :min="1" :max="1000"
              /></label>
              <label class="field"
                ><span>单设备最长登录（天）</span
                ><NInputNumber
                  v-model:value="configForm.sessionMaxLifetimeDays"
                  :min="1"
                  :max="365"
              /></label>
              <label class="field"
                ><span>访问 Token 上限（个）</span
                ><NInputNumber
                  v-model:value="configForm.sessionTokenMaxPerUser"
                  :min="1"
                  :max="1000"
              /></label>
              <label class="field"
                ><span>统计时长（分钟）</span
                ><NInputNumber v-model:value="configForm.loginWindowMinutes" :min="1" :max="1440"
              /></label>
              <label class="field"
                ><span>最多失败次数</span
                ><NInputNumber v-model:value="configForm.loginMaxAttempts" :min="1" :max="1000"
              /></label>
            </div>
            <p class="block-tip">{{ loginLimitHint }}</p>
            <div class="block-head">
              <h3>图片验证码防护</h3>
              <NSwitch v-model:value="configForm.loginCaptchaEnabled" />
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>触发阈值（次）</span
                ><NInputNumber
                  v-model:value="configForm.loginCaptchaThreshold"
                  :min="1"
                  :max="100"
                  :disabled="!configForm.loginCaptchaEnabled"
              /></label>
              <label class="field"
                ><span>统计时长（分钟）</span
                ><NInputNumber
                  v-model:value="configForm.loginCaptchaWindowMinutes"
                  :min="1"
                  :max="1440"
                  :disabled="!configForm.loginCaptchaEnabled"
              /></label>
              <label class="field"
                ><span>标记保持（分钟）</span
                ><NInputNumber
                  v-model:value="configForm.loginCaptchaDurationMinutes"
                  :min="1"
                  :max="1440"
                  :disabled="!configForm.loginCaptchaEnabled"
              /></label>
              <label class="field"
                ><span>验证码有效期（秒）</span
                ><NInputNumber
                  v-model:value="configForm.captchaTtlSeconds"
                  :min="30"
                  :max="1800"
                  :disabled="!configForm.loginCaptchaEnabled"
              /></label>
            </div>
            <p class="block-tip">{{ loginCaptchaHint }}</p>
          </article>

          <article class="block">
            <div class="block-head">
              <h3>分享</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('shares')"
                :disabled="configSectionDisabled('shares')"
                @click="saveConfigSection('shares', '分享配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>每月分享上限（条）</span
                ><NInputNumber v-model:value="configForm.shareMonthlyLimit" :min="0" :max="10000"
              /></label>
            </div>
            <p class="block-tip">
              分享上限按自然月统计每用户新建的分享数，当月已撤销的分享仍计入；填 0 表示不限制。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>日志</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('logs')"
                :disabled="configSectionDisabled('logs')"
                @click="saveConfigSection('logs', '日志配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>日志保留（天）</span
                ><NInputNumber v-model:value="configForm.logRetentionDays" :min="1" :max="365"
              /></label>
              <label class="field"
                ><span>日志单文件（MB）</span
                ><NInputNumber v-model:value="configForm.logMaxFileMb" :min="1" :max="1024"
              /></label>
            </div>
            <p class="block-tip">
              日志保留天数在下次日志清理时按新值执行；日志单文件大小需要重启服务生效。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>通知转发</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('forward')"
                :disabled="configSectionDisabled('forward')"
                @click="saveConfigSection('forward', '通知转发配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>外部转发失败重试次数</span
                ><NInputNumber v-model:value="configForm.forwardRetries" :min="0" :max="5"
              /></label>
              <label class="field"
                ><span>转发请求超时（秒）</span
                ><NInputNumber
                  v-model:value="configForm.forwardTimeoutSeconds"
                  :min="1"
                  :max="120"
              /></label>
              <label class="field"
                ><span>聊天合并静默窗口（毫秒）</span
                ><NInputNumber
                  v-model:value="configForm.chatQuietMs"
                  :min="100"
                  :max="60000"
                  :step="100"
              /></label>
              <label class="field"
                ><span>聊天合并最长等待（毫秒）</span
                ><NInputNumber
                  v-model:value="configForm.chatMaxWaitMs"
                  :min="1000"
                  :max="600000"
                  :step="1000"
              /></label>
              <label class="field"
                ><span>全局并发上限</span
                ><NInputNumber v-model:value="configForm.forwardMaxActive" :min="1" :max="200"
              /></label>
              <label class="field"
                ><span>单用户并发上限</span
                ><NInputNumber
                  v-model:value="configForm.forwardMaxActivePerUser"
                  :min="1"
                  :max="50"
              /></label>
            </div>
            <p class="block-tip">
              外部转发重试对全站生效：网络错误、429 和 5xx 会重试，4xx 不重试。并发上限控制同时进行的外部转发数量，全局上限不能小于单用户上限；聊天消息按静默窗口合并后转发，最长等待避免持续刷屏导致延迟过长。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>清理与保留</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('retention')"
                :disabled="configSectionDisabled('retention')"
                @click="saveConfigSection('retention', '清理与保留配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>文件库回收站保留（天）</span
                ><NInputNumber
                  v-model:value="configForm.retention.libraryTrashDays"
                  :min="1"
                  :max="3650"
              /></label>
              <label class="field"
                ><span>文件回收站孤儿条目保留（天）</span
                ><NInputNumber
                  v-model:value="configForm.retention.fileTrashOrphanDays"
                  :min="1"
                  :max="3650"
              /></label>
              <label class="field"
                ><span>草稿孤儿清理宽限（分钟）</span
                ><NInputNumber
                  v-model:value="configForm.retention.draftOrphanGraceMinutes"
                  :min="1"
                  :max="1440"
              /></label>
              <label class="field"
                ><span>未完成上传清理（天）</span
                ><NInputNumber
                  v-model:value="configForm.retention.staleUploadDays"
                  :min="1"
                  :max="3650"
              /></label>
              <label class="field"
                ><span>已撤销/过期分享保留（天）</span
                ><NInputNumber
                  v-model:value="configForm.retention.revokedShareDays"
                  :min="1"
                  :max="3650"
              /></label>
            </div>
            <p class="block-tip">
              用于自动清理过期的回收站内容、未完成上传、草稿正文和已撤销或过期的分享记录；调低后会在下次清理任务时按新值执行。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>内容配额</h3>
            </div>
            <p class="block-tip">
              配额是软上限：调低不会删除任何现有数据，超限用户只能先删除内容再新增；回收站内容继续占用总配额。恢复回收站内容不检查总配额，但仍会检查层级、目标目录数量或未完成待办数量等局部限制。
            </p>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">笔记</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsNotes')"
                  :disabled="configSectionDisabled('limitsNotes')"
                  @click="saveConfigSection('limitsNotes', '笔记配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>笔记数量</span
                  ><NInputNumber
                    v-model:value="configForm.limits.notes.count"
                    :min="1"
                    :max="1000000"
                /></label>
                <label class="field"
                  ><span>分类数量</span
                  ><NInputNumber
                    v-model:value="configForm.limits.notes.folders"
                    :min="1"
                    :max="2000"
                /></label>
                <label class="field"
                  ><span>层级深度</span
                  ><NInputNumber v-model:value="configForm.limits.notes.depth" :min="1" :max="32"
                /></label>
                <label class="field"
                  ><span>单目录笔记</span
                  ><NInputNumber
                    v-model:value="configForm.limits.notes.direct"
                    :min="1"
                    :max="100000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">书签</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsBookmarks')"
                  :disabled="configSectionDisabled('limitsBookmarks')"
                  @click="saveConfigSection('limitsBookmarks', '书签配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>书签数量</span
                  ><NInputNumber
                    v-model:value="configForm.limits.bookmarks.count"
                    :min="1"
                    :max="1000000"
                /></label>
                <label class="field"
                  ><span>分组数量</span
                  ><NInputNumber
                    v-model:value="configForm.limits.bookmarks.groups"
                    :min="1"
                    :max="2000"
                /></label>
                <label class="field"
                  ><span>层级深度</span
                  ><NInputNumber
                    v-model:value="configForm.limits.bookmarks.depth"
                    :min="1"
                    :max="32"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">媒体库</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsMedia')"
                  :disabled="configSectionDisabled('limitsMedia')"
                  @click="saveConfigSection('limitsMedia', '媒体库配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>图床图片</span
                  ><NInputNumber
                    v-model:value="configForm.limits.images.count"
                    :min="1"
                    :max="1000000"
                /></label>
                <label class="field"
                  ><span>壁纸</span
                  ><NInputNumber
                    v-model:value="configForm.limits.wallpapers.count"
                    :min="1"
                    :max="1000000"
                /></label>
                <label class="field"
                  ><span>音乐</span
                  ><NInputNumber
                    v-model:value="configForm.limits.music.tracks"
                    :min="1"
                    :max="1000000"
                /></label>
                <label class="field"
                  ><span>歌单</span
                  ><NInputNumber
                    v-model:value="configForm.limits.music.playlists"
                    :min="1"
                    :max="100000"
                /></label>
                <label class="field"
                  ><span>单歌单歌曲 / 播放队列</span
                  ><NInputNumber
                    v-model:value="configForm.limits.music.playlistTracks"
                    :min="1"
                    :max="5000"
                /></label>
                <label class="field"
                  ><span>音乐收藏</span
                  ><NInputNumber
                    v-model:value="configForm.limits.music.favorites"
                    :min="1"
                    :max="100000"
                /></label>
                <label class="field"
                  ><span>收藏歌单</span
                  ><NInputNumber
                    v-model:value="configForm.limits.music.favoritePlaylists"
                    :min="1"
                    :max="100000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">待办与提醒</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsReminders')"
                  :disabled="configSectionDisabled('limitsReminders')"
                  @click="saveConfigSection('limitsReminders', '待办与提醒配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>未完成待办</span
                  ><NInputNumber
                    v-model:value="configForm.limits.reminders.pending"
                    :min="1"
                    :max="100000"
                /></label>
                <label class="field"
                  ><span>待办总数</span
                  ><NInputNumber
                    v-model:value="configForm.limits.reminders.total"
                    :min="1"
                    :max="1000000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">SSH</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsSSH')"
                  :disabled="configSectionDisabled('limitsSSH')"
                  @click="saveConfigSection('limitsSSH', 'SSH 配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>主机数量</span
                  ><NInputNumber v-model:value="configForm.limits.ssh.hosts" :min="1" :max="2000"
                /></label>
                <label class="field"
                  ><span>分组数量</span
                  ><NInputNumber v-model:value="configForm.limits.ssh.groups" :min="1" :max="500"
                /></label>
                <label class="field"
                  ><span>分组层级</span
                  ><NInputNumber
                    v-model:value="configForm.limits.ssh.groupDepth"
                    :min="1"
                    :max="32"
                /></label>
                <label class="field"
                  ><span>快捷分组</span
                  ><NInputNumber
                    v-model:value="configForm.limits.ssh.quickGroups"
                    :min="1"
                    :max="200"
                /></label>
                <label class="field"
                  ><span>单分组快捷命令</span
                  ><NInputNumber
                    v-model:value="configForm.limits.ssh.quickCommandsPerGroup"
                    :min="1"
                    :max="500"
                /></label>
                <label class="field"
                  ><span>快捷命令总数</span
                  ><NInputNumber
                    v-model:value="configForm.limits.ssh.quickCommandsTotal"
                    :min="1"
                    :max="5000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">聊天与社交</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsChat')"
                  :disabled="configSectionDisabled('limitsChat')"
                  @click="saveConfigSection('limitsChat', '聊天与社交配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>群成员上限（含群主）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.chat.groupMembers"
                    :min="1"
                    :max="1000"
                /></label>
                <label class="field"
                  ><span>单用户建群数量（0 为不限）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.chat.groups"
                    :min="0"
                    :max="100000"
                /></label>
                <label class="field"
                  ><span>好友数量</span
                  ><NInputNumber
                    v-model:value="configForm.limits.friends.max"
                    :min="1"
                    :max="100000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">搜索</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsSearch')"
                  :disabled="configSectionDisabled('limitsSearch')"
                  @click="saveConfigSection('limitsSearch', '搜索配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>搜索引擎</span
                  ><NInputNumber
                    v-model:value="configForm.limits.search.engines"
                    :min="1"
                    :max="200"
                /></label>
                <label class="field"
                  ><span>搜索历史</span
                  ><NInputNumber
                    v-model:value="configForm.limits.search.history"
                    :min="1"
                    :max="1000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">文件</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsFiles')"
                  :disabled="configSectionDisabled('limitsFiles')"
                  @click="saveConfigSection('limitsFiles', '文件配额')"
                >
                  保存
                </NButton>
              </div>
              <p class="config-group">收藏与历史</p>
              <div class="config-grid">
                <label class="field"
                  ><span>文件收藏</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.favorites"
                    :min="1"
                    :max="1000"
                /></label>
                <label class="field"
                  ><span>文件历史</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.history"
                    :min="1"
                    :max="1000"
                /></label>
              </div>
              <p class="config-group">编辑、扫描与搜索</p>
              <div class="config-grid">
                <label class="field"
                  ><span>可编辑文本文件（MB）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.textFileMb"
                    :min="1"
                    :max="100"
                /></label>
                <label class="field"
                  ><span>离线下载单文件上限（GB）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.offlineDownloadGb"
                    :min="1"
                    :max="10240"
                /></label>
                <label class="field"
                  ><span>单次媒体扫描文件数</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.scanFiles"
                    :min="1"
                    :max="100000"
                /></label>
                <label class="field"
                  ><span>扫描错误记录条数</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.scanErrors"
                    :min="1"
                    :max="1000"
                /></label>
                <label class="field"
                  ><span>搜索扫描条目上限（0 为不限）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.searchEntries"
                    :min="0"
                    :max="10000000"
                /></label>
                <label class="field"
                  ><span>搜索最大层级（0 为不限）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.searchDepth"
                    :min="0"
                    :max="1024"
                /></label>
                <label class="field"
                  ><span>搜索结果保留（秒）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.searchSnapshotTtlSec"
                    :min="30"
                    :max="86400"
                /></label>
                <label class="field"
                  ><span>每用户搜索快照数</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.searchSnapshotsPerUser"
                    :min="1"
                    :max="32"
                /></label>
              </div>
              <p class="config-group">压缩包解压</p>
              <div class="config-grid">
                <label class="field"
                  ><span>解压文件数量上限</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.unzipMaxFiles"
                    :min="1"
                    :max="1000000"
                /></label>
                <label class="field"
                  ><span>解压后总大小上限（GB）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.unzipMaxGb"
                    :min="1"
                    :max="1024"
                /></label>
                <label class="field"
                  ><span>解压膨胀比上限</span
                  ><NInputNumber
                    v-model:value="configForm.limits.files.unzipMaxRatio"
                    :min="1"
                    :max="10000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">分享与剪贴板</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsSharing')"
                  :disabled="configSectionDisabled('limitsSharing')"
                  @click="saveConfigSection('limitsSharing', '分享与剪贴板配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>分享最长有效期（天）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.shares.maxExpireDays"
                    :min="1"
                    :max="3650"
                /></label>
                <label class="field"
                  ><span>剪贴板内容上限（MB）</span
                  ><NInputNumber
                    v-model:value="configForm.limits.clipboard.maxMb"
                    :min="1"
                    :max="100"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">通知与任务</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsNotify')"
                  :disabled="configSectionDisabled('limitsNotify')"
                  @click="saveConfigSection('limitsNotify', '通知与任务配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>通知保留条数</span
                  ><NInputNumber
                    v-model:value="configForm.limits.notifications.max"
                    :min="1"
                    :max="100000"
                /></label>
                <label class="field"
                  ><span>任务历史</span
                  ><NInputNumber
                    v-model:value="configForm.limits.tasks.history"
                    :min="1"
                    :max="1000"
                /></label>
              </div>
            </div>

            <div class="config-subsection">
              <div class="block-head">
                <h4 class="sub-title">通用</h4>
                <NButton
                  size="small"
                  type="primary"
                  :loading="isConfigSectionSaving('limitsGeneral')"
                  :disabled="configSectionDisabled('limitsGeneral')"
                  @click="saveConfigSection('limitsGeneral', '通用配额')"
                >
                  保存
                </NButton>
              </div>
              <div class="config-grid">
                <label class="field"
                  ><span>媒体列表每页上限</span
                  ><NInputNumber v-model:value="configForm.limits.pageSize" :min="1" :max="500"
                /></label>
                <label class="field"
                  ><span>批量操作上限</span
                  ><NInputNumber v-model:value="configForm.limits.bulk" :min="1" :max="1000000"
                /></label>
              </div>
              <p class="block-tip">
                批量操作上限用于笔记、书签、待办、图床、壁纸、音乐、SSH、文件等批量操作；媒体列表每页上限目前只限制图床和壁纸列表分页，其它列表使用各自固定上限。
              </p>
            </div>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>接口限流与并发</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('rateLimits')"
                :disabled="configSectionDisabled('rateLimits')"
                @click="saveConfigSection('rateLimits', '接口限流配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>全站 API</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.apiPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>免密登录请求 / 查询</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.authPasswordlessPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>验证码获取</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.authCaptchaPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>书签元数据抓取</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.bookmarkMetadataPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>书签图标处理</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.bookmarkIconPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>搜索引擎图标</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.searchIconPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>分享密码解锁</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.shareUnlockPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>SSH 连接测试</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.sshTestPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>通知转发测试</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.forwardTestPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>Subsonic 匿名封面 / 分钟</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.subsonicAnonymousCoverPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>Subsonic 认证请求 / 分钟</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.subsonicAuthenticatedPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>Subsonic 单 IP 请求 / 分钟</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.subsonicPerIpPerMinute"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>Subsonic 流并发（全局）</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.subsonicStreamConcurrency"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>Subsonic 流并发（单用户）</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.subsonicStreamPerUserConcurrency"
                  :min="1"
                  :max="100000"
              /></label>
              <label class="field"
                ><span>Subsonic 流并发（单 IP）</span
                ><NInputNumber
                  v-model:value="configForm.rateLimits.subsonicStreamPerIpConcurrency"
                  :min="1"
                  :max="100000"
              /></label>
            </div>
            <p class="block-tip">
              全站 API 是兜底限流（公开 API 功能路由使用后台配置的独立限流，不再叠加）；其它接口在此基础上再单独限制。
              验证码获取与免密登录请求按 IP 统计所有请求，状态查询只统计错误尝试。Subsonic
              的 /rest 接口使用独立限流：按 IP 兜底、匿名封面按 IP、认证请求按用户分别限流；stream 与
              download 同时限制全局、单用户、单 IP 并发连接数。保存在下一次请求时生效。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>书签抓取与图标缓存</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('bookmarks')"
                :disabled="configSectionDisabled('bookmarks')"
                @click="saveConfigSection('bookmarks', '书签抓取配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>页面抓取超时（毫秒）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.metadataTimeoutMs"
                  :min="500"
                  :max="60000"
              /></label>
              <label class="field"
                ><span>图标抓取超时（毫秒）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.iconTimeoutMs"
                  :min="500"
                  :max="60000"
              /></label>
              <label class="field"
                ><span>页面最大大小（KB）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.maxPageKb"
                  :min="16"
                  :max="10240"
              /></label>
              <label class="field"
                ><span>图标最大大小（KB）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.maxIconKb"
                  :min="16"
                  :max="10240"
              /></label>
              <label class="field"
                ><span>图标缓存成功 TTL（分钟）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.iconCacheSuccessMinutes"
                  :min="1"
                  :max="1440"
              /></label>
              <label class="field"
                ><span>图标缓存失败 TTL（分钟）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.iconCacheFailureMinutes"
                  :min="1"
                  :max="1440"
              /></label>
              <label class="field"
                ><span>网站图标缓存保留（天）</span
                ><NInputNumber
                  v-model:value="configForm.bookmarks.faviconCacheDays"
                  :min="1"
                  :max="365"
              /></label>
            </div>
            <p class="block-tip">
              控制书签元数据/图标抓取超时、响应大小上限以及图标缓存有效期。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>聊天与在线</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('chat')"
                :disabled="configSectionDisabled('chat')"
                @click="saveConfigSection('chat', '聊天与在线配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>好友申请有效（天）</span
                ><NInputNumber
                  v-model:value="configForm.chat.friendRequestTtlDays"
                  :min="1"
                  :max="365"
              /></label>
              <label class="field"
                ><span>好友申请记录保留（天）</span
                ><NInputNumber
                  v-model:value="configForm.chat.friendRequestRetentionDays"
                  :min="1"
                  :max="3650"
              /></label>
              <label class="field"
                ><span>抖一抖冷却（秒）</span
                ><NInputNumber
                  v-model:value="configForm.chat.nudgeCooldownSeconds"
                  :min="1"
                  :max="3600"
              /></label>
              <label class="field"
                ><span>离线状态确认延迟（秒）</span
                ><NInputNumber
                  v-model:value="configForm.chat.presenceOfflineDelaySeconds"
                  :min="1"
                  :max="300"
              /></label>
            </div>
            <p class="block-tip">
              好友申请过期后不能再通过；已处理或过期的申请记录超过保留天数后会被清理。离线确认延迟用于避免短暂断线导致频繁上下线通知。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>文件与版本</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('files')"
                :disabled="configSectionDisabled('files')"
                @click="saveConfigSection('files', '文件与版本配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-switch">
              <div>
                <strong>允许文件管理器访问配置目录（.haven）</strong>
                <p class="block-tip">
                  开启后超级管理员可以在文件管理器中读写配置、数据和日志；关闭时这些内容对文件管理器不可见。其他功能和分享不受影响。
                </p>
              </div>
              <NSwitch v-model:value="configForm.allowConfigDir" />
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>单文件保留版本数</span
                ><NInputNumber
                  v-model:value="configForm.filesRevisionMaxCount"
                  :min="1"
                  :max="1000"
              /></label>
              <label class="field"
                ><span>单文件版本总大小（MB）</span
                ><NInputNumber
                  v-model:value="configForm.filesRevisionMaxFileMb"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>单用户草稿和版本总大小（MB）</span
                ><NInputNumber
                  v-model:value="configForm.filesRevisionMaxUserMb"
                  :min="1"
                  :max="102400"
              /></label>
              <label class="field"
                ><span>离线下载超时（秒）</span
                ><NInputNumber
                  v-model:value="configForm.offlineDownloadTimeoutSeconds"
                  :min="5"
                  :max="600"
              /></label>
            </div>
            <p class="block-tip">
              超出数量或大小限制时会淘汰最旧的历史版本；单用户总大小不能小于单文件版本总大小。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>SSH 连接与会话</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('ssh')"
                :disabled="configSectionDisabled('ssh')"
                @click="saveConfigSection('ssh', 'SSH 连接与会话配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>连接超时（秒）</span
                ><NInputNumber v-model:value="configForm.ssh.connectTimeoutSeconds" :min="1" :max="60"
              /></label>
              <label class="field"
                ><span>测试连接超时（秒）</span
                ><NInputNumber v-model:value="configForm.ssh.testTimeoutSeconds" :min="1" :max="120"
              /></label>
              <label class="field"
                ><span>保活间隔（秒）</span
                ><NInputNumber
                  v-model:value="configForm.ssh.keepaliveIntervalSeconds"
                  :min="5"
                  :max="300"
              /></label>
              <label class="field"
                ><span>保活超时（秒）</span
                ><NInputNumber
                  v-model:value="configForm.ssh.keepaliveTimeoutSeconds"
                  :min="1"
                  :max="300"
              /></label>
              <label class="field"
                ><span>终端心跳间隔（秒）</span
                ><NInputNumber
                  v-model:value="configForm.ssh.terminalHeartbeatIntervalSeconds"
                  :min="5"
                  :max="300"
              /></label>
              <label class="field"
                ><span>终端心跳超时（秒）</span
                ><NInputNumber
                  v-model:value="configForm.ssh.terminalHeartbeatTimeoutSeconds"
                  :min="10"
                  :max="3600"
              /></label>
              <label class="field"
                ><span>SFTP 空闲超时（分钟）</span
                ><NInputNumber
                  v-model:value="configForm.ssh.sftpIdleTimeoutMinutes"
                  :min="1"
                  :max="1440"
              /></label>
              <label class="field"
                ><span>单用户终端会话上限</span
                ><NInputNumber
                  v-model:value="configForm.ssh.maxTerminalSessionsPerUser"
                  :min="1"
                  :max="100"
              /></label>
              <label class="field"
                ><span>单用户 SFTP 会话上限</span
                ><NInputNumber
                  v-model:value="configForm.ssh.maxSftpSessionsPerUser"
                  :min="1"
                  :max="20"
              /></label>
            </div>
            <p class="block-tip">
              保存后立即生效：连接与保活参数用于新建立的 SSH 连接；会话上限对之后新建的终端和 SFTP 会话生效；终端心跳超时必须大于心跳间隔。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>后台与调度</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('operations')"
                :disabled="configSectionDisabled('operations')"
                @click="saveConfigSection('operations', '后台与调度配置')"
              >
                保存
              </NButton>
            </div>
            <div class="config-grid">
              <label class="field"
                ><span>服务重启冷却（秒）</span
                ><NInputNumber
                  v-model:value="configForm.operations.restartCooldownSeconds"
                  :min="1"
                  :max="3600"
              /></label>
              <label class="field"
                ><span>待办调度间隔（秒）</span
                ><NInputNumber
                  v-model:value="configForm.operations.reminderSchedulerIntervalSeconds"
                  :min="5"
                  :max="3600"
              /></label>
            </div>
            <p class="block-tip">
              重启冷却用于限制两次服务重启操作的最小间隔；待办调度间隔在下一轮调度时按新值执行。
            </p>
          </article>

          <article v-if="isSuper" class="block">
            <div class="block-head">
              <h3>自定义代码</h3>
              <NButton
                size="small"
                type="primary"
                :loading="isConfigSectionSaving('customCode')"
                :disabled="configSectionDisabled('customCode')"
                @click="saveConfigSection('customCode', '自定义代码')"
              >
                保存
              </NButton>
            </div>
            <FormField label="自定义 head 代码（HTML / CSS / JS）"
              ><NInput
                v-model:value="configForm.customHead"
                type="textarea"
                :autosize="{ minRows: 3, maxRows: 10 }"
                placeholder="会注入到页面 </head> 前，例如统计脚本、meta、样式"
              />
            </FormField>
            <FormField label="自定义 body 代码（HTML / JS）"
              ><NInput
                v-model:value="configForm.customBody"
                type="textarea"
                :autosize="{ minRows: 3, maxRows: 10 }"
                placeholder="会注入到页面 </body> 前"
              />
            </FormField>
            <p class="block-tip">
              自定义代码拥有页面脚本权限，仅超级管理员可修改；保存后刷新页面生效。
            </p>
          </article>

          <article v-if="isSuper" class="row">
            <div>
              <h3>敏感字段加密密钥</h3>
              <p class="block-tip">
                当前密钥：{{ adminConfig?.secretKeyId ?? '—' }}。轮换会重新加密所有 SSH 凭据和
                Subsonic 密码，建议先备份数据目录。
              </p>
            </div>
            <NButton
              size="small"
              type="warning"
              ghost
              :loading="secretRotating"
              @click="rotateSecretKey"
            >
              轮换密钥
            </NButton>
          </article>

          <template v-if="isSuper">
            <article class="row">
              <div>
                <h3>清理未使用的文件</h3>
                <p class="block-tip">
                  平时删除内容不会删除文件；只有在这里手动清理时，才会把不再被使用的文件移到临时目录（而不是直接删除），并立即删除已无引用的文件草稿和历史版本正文文件。仍被使用的内容不会移动或删除。
                </p>
              </div>
              <NButton size="small" :loading="libraryBusy" @click="cleanupLibrary">
                清理未使用的文件
              </NButton>
            </article>

            <article class="row">
              <div>
                <h3>彻底删除待清理文件</h3>
                <p class="block-tip">
                  清理未使用的文件时移入临时目录的内容会永久删除，无法恢复；仍被使用的内容不在其中。待清理文件会按「清理与保留」中设置的天数保留，到期后自动永久删除，也可以现在手动彻底删除。
                </p>
              </div>
              <NButton
                size="small"
                type="error"
                ghost
                :loading="trashBusy"
                @click="deleteLibraryTrash"
              >
                彻底删除待清理文件
              </NButton>
            </article>

            <article class="row">
              <div>
                <h3>清理缩略图</h3>
                <p class="block-tip">
                  直接删除选中的缩略图，不影响原图/原文件；之后会按需重新生成。
                </p>
                <NCheckboxGroup v-model:value="thumbScopes">
                  <div class="thumb-scopes">
                    <NCheckbox
                      v-for="item in THUMB_SCOPE_OPTIONS"
                      :key="item.value"
                      :value="item.value"
                    >
                      {{ item.label }}
                    </NCheckbox>
                  </div>
                </NCheckboxGroup>
              </div>
              <NButton size="small" :loading="thumbBusy" @click="cleanupThumbnails">
                清理缩略图
              </NButton>
            </article>
          </template>

          <article v-if="isSuper" class="row">
            <div>
              <h3>整理存储空间</h3>
              <p class="block-tip">
                重新整理数据文件，回收已删除内容占用的空间；执行时会短暂占用资源。
              </p>
            </div>
            <NButton size="small" :loading="vacuumBusy" @click="vacuumDatabase">
              开始整理
            </NButton>
          </article>
          </template>
        </div>
      </section>

      <FormDialog
        :show="tokenCreateOpen"
        title="新建访问 Token"
        width="sm"
        @mask-click="confirmTokenCreateMask"
        @esc="closeCreateToken"
        @update:show="(value) => !value && closeCreateToken()"
      >
        <NForm label-placement="top" size="small">
          <FormField label="名称" hint="用于区分用途，例如：AI 笔记助手">
            <NInput
              v-model:value="tokenCreateForm.name"
              maxlength="64"
              placeholder="Token 名称"
            />
          </FormField>
          <FormField label="有效期">
            <Select v-model:value="tokenCreateForm.expiry" :options="tokenExpiryOptions" />
          </FormField>
          <FormField v-if="tokenCreateForm.expiry === 'custom'" label="自定义天数">
            <NInputNumber
              v-model:value="tokenCreateForm.customDays"
              :min="1"
              :max="3650"
              style="width: 100%"
            />
          </FormField>
        </NForm>
        <template #footer>
          <FormActions
            submit-text="创建 Token"
            :loading="tokenCreateBusy"
            @cancel="closeCreateToken()"
            @submit="submitCreateToken"
          />
        </template>
      </FormDialog>

      <FormDialog
        :show="tokenPropsOpen"
        title="Token 属性"
        width="sm"
        mask-closable
        close-on-esc
        @update:show="(value) => !value && (tokenPropsOpen = false)"
      >
        <div v-if="tokenPropsTarget" class="token-props">
          <div class="token-props-head">
            <span class="session-icon"><IconKey /></span>
            <div class="token-props-heading">
              <span class="token-props-name">{{ tokenPropsTarget.name }}</span>
              <span class="badge">{{ tokenPropsTarget.expired ? '已过期' : '有效' }}</span>
            </div>
          </div>
          <dl class="token-props-list">
            <div class="token-props-row">
              <dt>Token 前缀</dt>
              <dd><code class="token-prefix">{{ tokenPropsTarget.prefix }}…</code></dd>
            </div>
            <div class="token-props-row">
              <dt>权限范围</dt>
              <dd>{{ tokenScopesText(tokenPropsTarget.scopes) }}</dd>
            </div>
            <div class="token-props-row">
              <dt>创建时间</dt>
              <dd>{{ formatTokenExpiry(tokenPropsTarget.createdAt) }}</dd>
            </div>
            <div class="token-props-row">
              <dt>最近使用</dt>
              <dd>{{ formatTokenLastUsed(tokenPropsTarget.lastUsedAt) }}</dd>
            </div>
            <div class="token-props-row">
              <dt>过期时间</dt>
              <dd>{{ formatTokenExpiry(tokenPropsTarget.expiresAt) }}</dd>
            </div>
          </dl>
        </div>
      </FormDialog>

      <FormDialog
        :show="tokenCreatedOpen"
        title="访问 Token 已创建"
        width="sm"
        @update:show="(value) => !value && (tokenCreatedOpen = false)"
      >
        <p class="block-tip">明文 Token 只显示这一次，请立即复制并妥善保存。</p>
        <div class="inline">
          <NInput :value="tokenCreatedValue" readonly style="max-width: 22rem" />
          <NButton size="small" @click="copyCreatedToken">
            <template #icon><IconCopy /></template>
            复制
          </NButton>
        </div>
        <template #footer>
          <div class="token-created-actions">
            <NButton size="small" type="primary" @click="tokenCreatedOpen = false">
              我已保存
            </NButton>
          </div>
        </template>
      </FormDialog>

      <FormDialog
        :show="deleteAccountOpen"
        title="注销账号"
        width="sm"
        @mask-click="confirmDeleteAccountMask"
        @esc="closeDeleteAccountNow"
        @update:show="(value) => !value && closeDeleteAccountNow()"
      >
        <NForm label-placement="top" size="small">
          <p class="danger-tip">
            这会永久删除账号和全部数据，包括聊天、笔记、文件管理目录和书签，无法恢复。
          </p>
          <FormField label="当前密码">
            <NInput
              v-model:value="deleteAccountForm.password"
              type="password"
              show-password-on="click"
              placeholder="确认当前密码"
            />
          </FormField>
          <FormField v-if="currentUser?.twoFactorEnabled" label="两步验证码">
            <NInput v-model:value="deleteAccountForm.code" maxlength="6" placeholder="6 位验证码" />
          </FormField>
        </NForm>
        <template #footer>
          <FormActions
            submit-text="永久删除我的账号"
            danger
            :loading="deleteAccountBusy"
            @cancel="closeDeleteAccountNow()"
            @submit="submitDeleteAccount"
          />
        </template>
      </FormDialog>
    </main>

    <ImageViewer
      v-if="avatarViewerOpen"
      :images="avatarViewerImages"
      :start="0"
      @close="avatarViewerOpen = false"
    />
  </div>
</template>

<style scoped>
.settings-app {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  background: var(--h-surface);
  container-type: inline-size;
}

.tabs {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  gap: 0.125rem;
  width: 10.5rem;
  padding: 0.5rem;
  border-right: 1px solid var(--h-border);
}

.tab {
  display: flex;
  gap: 0.4375rem;
  align-items: center;
  height: 2.125rem;
  padding: 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
}

.tab:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.tab.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.tabs-foot {
  margin-top: auto;
  padding: 0.5rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.content {
  flex: 1;
  min-width: 0;
  min-height: 0;
  padding: 1rem;
  overflow-y: auto;
}

.content.admin-content {
  display: flex;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
}

.panel {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  max-width: 42rem;
}

.admin-panel {
  flex: 1;
  gap: 0;
  min-height: 0;
  max-width: none;
}

.admin-body {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.75rem;
  min-height: 0;
  padding: 0 1rem 1rem;
  overflow-y: auto;
}

.pin-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.pin-row {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  padding: 0.5rem 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.pin-glyph {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.875rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.4375rem;
}

.pin-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.pin-name {
  font-size: 0.8125rem;
  font-weight: 500;
  color: var(--h-text);
}

.pin-meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.pin-hint {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.admin-tabs {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.1875rem;
  padding: 0.1875rem;
  margin: 1rem 1rem 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.admin-tabs button {
  height: 1.625rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.admin-tabs button:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.admin-tabs button.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.danger-zone {
  border-color: color-mix(in oklab, var(--h-danger) 38%, var(--h-border));
}

.danger-zone h3 {
  color: var(--h-danger);
}

.danger-tip {
  padding: 0.5rem 0.625rem;
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 10%, transparent);
  border: 1px solid color-mix(in oklab, var(--h-danger) 28%, transparent);
  border-radius: 0.5rem;
}

.panel-head h2 {
  margin: 0;
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.panel-head p {
  margin: 0.1875rem 0 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.avatar-row {
  display: flex;
  gap: 0.875rem;
  align-items: center;
  padding: 0.875rem;
  background: color-mix(in oklab, var(--h-surface-2) 78%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.avatar {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 4rem;
  height: 4rem;
  overflow: hidden;
  font-size: 1.5rem;
  font-weight: 600;
  color: #fff;
  background: linear-gradient(140deg, var(--h-primary), #6366f1);
  border-radius: 1rem;
  box-shadow: 0 0.375rem 1rem color-mix(in oklab, #000 14%, transparent);
}

.avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: center;
}

.avatar.clickable {
  cursor: zoom-in;
  transition:
    transform 0.15s ease,
    box-shadow 0.15s ease;
}

.avatar.clickable:hover {
  box-shadow:
    0 0 0 3px color-mix(in oklab, var(--h-primary) 20%, transparent),
    0 0.375rem 1rem color-mix(in oklab, #000 14%, transparent);
  transform: scale(1.03);
}

.avatar-actions {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  min-width: 0;
}

.avatar-buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 0.3125rem;
  align-items: center;
}

.tip {
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.5;
  color: var(--h-text-dim);
}

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
  gap: 0.5rem;
}

.config-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(9rem, 1fr));
  gap: 0.5rem;
}

.thumb-scopes {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 0.75rem;
  margin-top: 0.375rem;
}

.sub-title {
  margin: 0.25rem 0 0;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.config-subsection {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  padding-top: 0.75rem;
  border-top: 1px solid var(--h-border);
}

.config-subsection .sub-title {
  margin: 0;
}

.config-group {
  margin: 0.375rem 0 0;
  font-size: 0.625rem;
  font-weight: 600;
  color: var(--h-text);
}

.kind-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(9rem, 1fr));
  gap: 0.25rem 0.75rem;
  padding: 0.375rem 0.5rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.field-icon {
  color: var(--h-text-dim);
}

.actions {
  display: flex;
  gap: 0.5rem;
  align-items: center;
}

.block,
.row {
  padding: 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.block {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.row {
  display: flex;
  gap: 1rem;
  align-items: center;
  justify-content: space-between;
}

.block h3,
.row h3 {
  margin: 0;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.block h3 {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.block-icon {
  width: 0.875rem;
  height: 0.875rem;
  color: var(--h-text-dim);
}

.block-head {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
}

.block-tip {
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.65;
  color: var(--h-text-dim);
}

.config-switch {
  display: flex;
  gap: 0.75rem;
  align-items: flex-start;
  justify-content: space-between;
  padding: 0.5rem 0;
}

.config-switch strong {
  font-size: 0.6875rem;
  color: var(--h-text-strong);
}

.badge {
  padding: 0.0625rem 0.375rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.badge.on {
  color: var(--h-success);
  border-color: color-mix(in oklab, var(--h-success) 40%, transparent);
}

.inline {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
}

.inline .n-input {
  flex: 1;
  min-width: 10rem;
}

.session-list {
  /* 抵消 .block 右内边距，让虚拟列表滚动条贴到卡片最右侧 */
  flex: none;
  margin-right: -0.75rem;
}

.session-check-placeholder {
  flex-shrink: 0;
  width: 1rem;
}

.session-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.5rem;
  margin-bottom: 0.375rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.session-row.current {
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.session-row.selected {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.session-row.expired {
  opacity: 0.62;
}

.token-prefix {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}


.token-props {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.token-props-head {
  display: flex;
  gap: 0.5rem;
  align-items: center;
}

.token-props-heading {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
}

.token-props-name {
  overflow: hidden;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.token-props-list {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  margin: 0;
}

.token-props-row {
  display: grid;
  grid-template-columns: 6rem minmax(0, 1fr);
  gap: 0.75rem;
  padding: 0.4375rem 0.625rem;
  font-size: 0.75rem;
  border-radius: 0.375rem;
}

.token-props-row:nth-child(odd) {
  background: var(--h-surface-2);
}

.token-props-row dt {
  color: var(--h-text-dim);
}

.token-props-row dd {
  min-width: 0;
  margin: 0;
  color: var(--h-text);
  word-break: break-all;
}

.token-created-actions {
  display: flex;
  justify-content: flex-end;
}

.session-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.875rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.4375rem;
}

.session-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.session-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.session-meta {
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.token-row {
  cursor: pointer;
}

.twofa-setup {
  display: flex;
  gap: 0.75rem;
  align-items: flex-start;
}

.twofa-setup img {
  width: 9rem;
  height: 9rem;
  background: #fff;
  border-radius: 0.5rem;
}

.twofa-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.twofa-info p {
  margin: 0;
}

.secret {
  padding: 0.25rem 0.375rem;
  overflow-wrap: anywhere;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: var(--h-surface);
  border: 1px dashed var(--h-border);
  border-radius: 0.3125rem;
}

.twofa-codes {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  padding: 0.75rem;
  margin-bottom: 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.twofa-codes p {
  margin: 0;
}

.twofa-codes-head {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  color: var(--h-text);
}

.twofa-codes-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(10.5rem, 1fr));
  gap: 0.375rem;
}

.twofa-codes-grid code {
  padding: 0.3125rem 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  text-align: center;
  background: var(--h-bg);
  border-radius: 0.3125rem;
  user-select: all;
}

.twofa-recovery-status {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin-top: 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

/* 侧边栏跟随设置窗口宽度收缩：窗口窄了先隐藏文字，只剩图标 */
@container (max-width: 36rem) {
  .tabs {
    width: 3.25rem;
    padding: 0.375rem;
  }

  .tab span,
  .tabs-foot {
    display: none;
  }

  .tab {
    justify-content: center;
    padding: 0;
  }

  .content {
    padding: 0.75rem;
  }

  .content.admin-content {
    padding: 0;
  }

  .admin-tabs {
    margin: 0.75rem;
  }

  .admin-body {
    padding: 0 0.75rem 0.75rem;
  }

  .twofa-setup {
    flex-direction: column;
    align-items: center;
  }
}

@container (max-width: 26rem) {
  .tabs {
    width: 2.75rem;
    padding: 0.25rem;
  }

  .tab {
    height: 1.875rem;
  }

  .content {
    padding: 0.625rem;
  }

  .content.admin-content {
    padding: 0;
  }

  .admin-tabs {
    margin: 0.625rem;
  }

  .admin-body {
    padding: 0 0.625rem 0.625rem;
  }
}
</style>
