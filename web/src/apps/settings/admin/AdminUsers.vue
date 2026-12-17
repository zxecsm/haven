<script setup lang="ts">
import IconPlus from '~icons/lucide/plus';
import IconRefresh from '~icons/lucide/refresh-cw';
import { NButton, NCheckbox, NForm, NInput, NSelect, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, onMounted, reactive, ref } from 'vue';
import { useElementSize } from '@vueuse/core';

import { adminApi } from '@/api/admin';
import CatEmpty from '@/components/CatEmpty.vue';
import HighlightText from '@/components/HighlightText.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import type { VirtualListAnchor } from '@/composables/useVirtualListController';
import { useAuthStore } from '@/stores/auth';
import { useSettingsStore } from '@/stores/settings';
import type { AdminUser, AdminUserList, UserSession } from '@/types/api';
import { avatarThumb } from '@/utils/avatar';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { scrollListToTop } from '@/utils/scroll';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';

const message = useMessage();
const dialog = useSafeDialog();
const auth = useAuthStore();
const settings = useSettingsStore();
const root = ref<HTMLElement>();
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < 640);

const data = ref<AdminUserList | null>(null);
const loading = ref(false);
const loadingMore = ref(false);
const nextCursor = ref<string | null>(null);
const listError = ref('');
const listRef = ref<{
  capturePosition: () => VirtualListAnchor;
  restorePosition: (anchor: VirtualListAnchor) => Promise<boolean>;
  scrollToTop: () => void;
} | null>(null);
/** 名义行高，只用于计算列表容器高度，约等于真实渲染高度（3.125rem ≈ 50px） */
const userRowSize = computed(() => Math.round(3.125 * BASE_FONT_SIZE * settings.scale));
/**
 * 虚拟列表的 item-size 必须是「最小行高」：vueuc 按 `ceil(视口高 / item-size) + 1`
 * 决定渲染多少行，估大了滚动时底部会少渲染一段空白。用户行最矮约 2.8rem。
 */
const userItemSize = computed(() => Math.round(2.5 * BASE_FONT_SIZE * settings.scale));
const listHeight = computed(() =>
  Math.min(
    Math.max(1, data.value?.items.length ?? 0) * userRowSize.value,
    Math.round(32 * BASE_FONT_SIZE * settings.scale),
  ),
);
const selected = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const busy = ref(false);
const isSuper = computed(() => auth.user?.role === 'superadmin');

const transferOpen = ref(false);
const transferTarget = ref<AdminUser | null>(null);
const transferForm = reactive({ password: '', code: '' });
const transferring = ref(false);

const query = reactive({
  q: '',
  status: '' as '' | 'active' | 'disabled',
  role: '' as '' | 'superadmin' | 'admin' | 'member',
  page: 1,
  pageSize: 50,
});

const statusOptions = [
  { label: '全部状态', value: '' },
  { label: '启用', value: 'active' },
  { label: '停用', value: 'disabled' },
];
const roleOptions = [
  { label: '全部角色', value: '' },
  { label: '超级管理员', value: 'superadmin' },
  { label: '管理员', value: 'admin' },
  { label: '成员', value: 'member' },
];

const addOpen = ref(false);
const addForm = reactive({
  username: '',
  displayName: '',
  password: '',
  role: 'member' as 'admin' | 'member',
});
const passwordOpen = ref(false);
const passwordTarget = ref<AdminUser | null>(null);
const passwordForm = reactive({ password: '', confirm: '' });

const addGuard = useDirtyForm(
  () => [addForm.username, addForm.displayName, addForm.password, addForm.role],
  () => {
    addOpen.value = false;
  },
  '用户信息已经填写，关闭后不会保留。',
);
const { closeNow: closeAddNow, confirmMaskClose: confirmAddMask } = addGuard;

const passwordGuard = useDirtyForm(
  () => [passwordForm.password, passwordForm.confirm],
  () => {
    passwordOpen.value = false;
  },
  '密码已经填写，关闭后不会保留。',
);
const { closeNow: closePasswordNow, confirmMaskClose: confirmPasswordMask } = passwordGuard;

const transferGuard = useDirtyForm(
  () => [transferForm.password, transferForm.code],
  () => {
    transferOpen.value = false;
  },
  '转移信息已经填写，关闭后不会保留。',
);
const { closeNow: closeTransferNow, confirmMaskClose: confirmTransferMask } = transferGuard;

const sessionsOpen = ref(false);
const sessionTarget = ref<AdminUser | null>(null);
const sessions = ref<UserSession[]>([]);
const sessionsLoading = ref(false);
const sessionsBusy = ref(false);

const items = computed(() => data.value?.items ?? []);
const pageIds = computed(() =>
  items.value.filter((item) => canManage(item)).map((item) => item.id),
);
const allChecked = computed(
  () => pageIds.value.length > 0 && pageIds.value.every((id) => selected.value.has(id)),
);

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败';
}

function userQuery(cursor?: string) {
  return adminApi.users({
    q: query.q.trim() || undefined,
    status: query.status || undefined,
    role: query.role || undefined,
    page: 1,
    pageSize: query.pageSize,
    cursor,
  });
}

async function load(): Promise<void> {
  loading.value = true;
  listError.value = '';
  try {
    const page = await userQuery();
    data.value = page;
    nextCursor.value = page.nextCursor;
    selected.value = new Set();
    selectionAnchor.value = null;
    listRef.value?.scrollToTop();
  } catch (error) {
    message.error(errorText(error));
  } finally {
    loading.value = false;
  }
}

async function loadMore(): Promise<void> {
  const cursor = nextCursor.value;
  if (!cursor || loading.value || loadingMore.value) return;

  loadingMore.value = true;
  listError.value = '';
  try {
    const page = await userQuery(cursor);
    if (!data.value) return;
    const known = new Set(data.value.items.map((user) => user.id));
    data.value = {
      ...page,
      items: [...data.value.items, ...page.items.filter((user) => !known.has(user.id))],
    };
    nextCursor.value = page.nextCursor;
  } catch (error) {
    listError.value = errorText(error);
  } finally {
    loadingMore.value = false;
  }
}

/** 当前筛选条件是否接纳该用户，用于本地插入/更新时与筛选保持一致 */
function matchesQuery(user: AdminUser): boolean {
  const q = query.q.trim().toLowerCase();
  if (
    q &&
    !user.username.toLowerCase().includes(q) &&
    !(user.displayName ?? '').toLowerCase().includes(q)
  ) {
    return false;
  }
  if (query.status && user.status !== query.status) return false;
  if (query.role && user.role !== query.role) return false;
  return true;
}

/** 本地替换一条用户记录；不重新请求列表，滚动位置保持不变 */
function patchUser(id: string, patch: Partial<AdminUser>): void {
  if (!data.value) return;
  if (!data.value.items.some((user) => user.id === id)) return;
  const items = data.value.items.map((user) => (user.id === id ? { ...user, ...patch } : user));
  data.value = { ...data.value, items };
}

/** 本地插入新建用户（服务端按创建时间倒序，新用户位于最前） */
function insertUser(user: AdminUser): void {
  if (!data.value || !matchesQuery(user)) return;
  data.value = { ...data.value, items: [user, ...data.value.items], total: data.value.total + 1 };
  adjustSummary({
    total: 1,
    active: user.status === 'active' ? 1 : 0,
    disabled: user.status === 'disabled' ? 1 : 0,
    admins: user.role === 'admin' || user.role === 'superadmin' ? 1 : 0,
    online: user.online ? 1 : 0,
  });
}

/** 从当前视图移除行（用户本身仍存在），仅同步筛选后的总数 */
function dropFromView(ids: string[]): AdminUser[] {
  if (!data.value || ids.length === 0) return [];
  const dropped = new Set(ids);
  const gone = data.value.items.filter((user) => dropped.has(user.id));
  if (gone.length === 0) return [];
  data.value = {
    ...data.value,
    items: data.value.items.filter((user) => !dropped.has(user.id)),
    total: Math.max(0, data.value.total - gone.length),
  };
  const next = new Set(selected.value);
  for (const id of dropped) next.delete(id);
  selected.value = next;
  if (selectionAnchor.value && dropped.has(selectionAnchor.value)) selectionAnchor.value = null;
  return gone;
}

/** 删除成功后从本地列表移除用户，并同步概览计数与相关弹窗引用 */
function removeUsers(ids: string[]): void {
  const gone = dropFromView(ids);
  if (gone.length === 0) return;
  adjustSummary({
    total: -gone.length,
    active: -gone.filter((user) => user.status === 'active').length,
    disabled: -gone.filter((user) => user.status === 'disabled').length,
    admins: -gone.filter((user) => user.role === 'admin' || user.role === 'superadmin').length,
    online: -gone.filter((user) => user.online).length,
  });
  const removed = new Set(ids);
  if (sessionTarget.value && removed.has(sessionTarget.value.id)) sessionTarget.value = null;
  if (passwordTarget.value && removed.has(passwordTarget.value.id)) passwordTarget.value = null;
  if (transferTarget.value && removed.has(transferTarget.value.id)) transferTarget.value = null;
}

/** 局部调整顶部概览计数，避免 CRUD 后统计失真 */
function adjustSummary(delta: Partial<AdminUserList['summary']>): void {
  if (!data.value) return;
  const summary = { ...data.value.summary };
  summary.total = Math.max(0, summary.total + (delta.total ?? 0));
  summary.active = Math.max(0, summary.active + (delta.active ?? 0));
  summary.disabled = Math.max(0, summary.disabled + (delta.disabled ?? 0));
  summary.admins = Math.max(0, summary.admins + (delta.admins ?? 0));
  summary.online = Math.max(0, summary.online + (delta.online ?? 0));
  data.value = { ...data.value, summary };
}

onMounted(load);

function applyFilters(): void {
  query.page = 1;
  void load();
  scrollListToTop(root.value);
}

function toggle(id: string): void {
  const next = new Set(selected.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selected.value = next;
  selectionAnchor.value = id;
}

/** Shift 范围选择：只取当前页、当前可管理的用户，最多 200 人 */
function selectRange(id: string): void {
  const manageable = pageIds.value;
  const anchor = selectionAnchor.value;
  const to = manageable.indexOf(id);
  if (to < 0) return;

  const from = anchor ? manageable.indexOf(anchor) : -1;
  if (from < 0) {
    toggle(id);
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  const range = manageable.slice(start, end + 1);
  selected.value = new Set(range.slice(0, 200));
  selectionAnchor.value = id;
  if (range.length > 200) {
    message.warning('一次最多选择 200 人');
  }
}

function onSelectClick(user: AdminUser, event: MouseEvent): void {
  if (!event.shiftKey && !event.ctrlKey && !event.metaKey) return;
  event.preventDefault();
  event.stopPropagation();
  if (!canManage(user)) return;
  if (event.shiftKey) selectRange(user.id);
  else toggle(user.id);
}

function onRowClick(user: AdminUser, event: MouseEvent): void {
  if (!event.shiftKey && !event.ctrlKey && !event.metaKey) return;
  const target = event.target as HTMLElement | null;
  if (target?.closest('button, a, input, .n-checkbox, .row-actions')) return;
  event.preventDefault();
  if (!canManage(user)) return;
  if (event.shiftKey) selectRange(user.id);
  else toggle(user.id);
}

function toggleAll(): void {
  if (allChecked.value) {
    clearSelection();
    return;
  }
  selected.value = new Set(pageIds.value.slice(0, 200));
  selectionAnchor.value = null;
}

function clearSelection(): void {
  selected.value = new Set();
  selectionAnchor.value = null;
}

function isSelf(user: AdminUser): boolean {
  return user.id === auth.user?.id;
}

/** 超级管理员不可操作；管理员不能操作其他管理员 */
function canManage(user: AdminUser): boolean {
  if (user.role === 'superadmin') return false;
  return isSuper.value || user.role !== 'admin';
}

function roleLabel(role: AdminUser['role']): string {
  return role === 'superadmin' ? '超级管理员' : role === 'admin' ? '管理员' : '成员';
}

function changeRole(user: AdminUser): void {
  const role = user.role === 'admin' ? 'member' : 'admin';
  const demote = role === 'member';
  dialog.warning({
    title: demote ? '降为成员' : '设为管理员',
    content: demote
      ? `将「${user.username}」降为成员会立即退出其所有登录设备，确定继续吗？`
      : `将「${user.username}」设为管理员后，该用户可以访问管理控制台（仍不能操作其他管理员）。`,
    positiveText: demote ? '降为成员' : '设为管理员',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await adminApi.setUserRole(user.id, role);
        message.success(demote ? '已降为成员' : '已设为管理员');
        // 降为成员会清空会话，服务端已同步退出所有设备
        patchUser(user.id, {
          role,
          ...(demote ? { sessionCount: 0, online: false, lastSeenAt: null } : {}),
        });
        adjustSummary({
          admins: demote ? -1 : 1,
          online: demote && user.online ? -1 : 0,
        });
        if (!matchesQuery({ ...user, role })) dropFromView([user.id]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function openTransfer(user: AdminUser): void {
  transferTarget.value = user;
  transferForm.password = '';
  transferForm.code = '';
  transferOpen.value = true;
  transferGuard.markClean();
}

async function submitTransfer(): Promise<void> {
  const target = transferTarget.value;
  if (!target) return;
  transferring.value = true;
  try {
    await adminApi.transferSuperadmin(
      target.id,
      transferForm.password,
      transferForm.code.trim() || undefined,
    );
    closeTransferNow();
    message.success('超级管理员身份已转移');
    await auth.fetchUser();
    patchUser(target.id, { role: 'superadmin' });
    if (auth.user) patchUser(auth.user.id, { role: auth.user.role });
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    transferring.value = false;
  }
}

function initial(name: string): string {
  return (name.trim()[0] ?? '?').toUpperCase();
}

/** 头像地址存在且没有加载失败时才显示图片，否则回退到首字色块 */
function showAvatar(url: string | null | undefined): boolean {
  return Boolean(url) && !imageFailed(url);
}

function formatTime(ms: number | null): string {
  if (!ms) return '—';
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function addUser(): void {
  addForm.username = '';
  addForm.displayName = '';
  addForm.password = '';
  addForm.role = 'member';
  addOpen.value = true;
  addGuard.markClean();
}

async function submitAdd(): Promise<void> {
  const username = addForm.username.trim();
  if (!username) {
    message.warning('请输入用户名');
    return;
  }
  if (!/^[A-Za-z0-9_]{2,32}$/.test(username)) {
    message.warning('用户名只能包含字母、数字和下划线，长度 2-32');
    return;
  }
  if (addForm.password.length < 6) {
    message.warning('初始密码至少 6 位');
    return;
  }
  busy.value = true;
  try {
    const created = await adminApi.createUser({
      username,
      displayName: addForm.displayName.trim() || undefined,
      password: addForm.password,
      role: addForm.role,
    });
    closeAddNow();
    message.success('用户已创建');
    insertUser(created);
  } catch (error) {
    message.error(errorText(error));
  } finally {
    busy.value = false;
  }
}

function randomPassword(): void {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789!@#$%';
  const bytes = new Uint32Array(16);
  crypto.getRandomValues(bytes);
  let value = '';
  for (const byte of bytes) value += chars[byte % chars.length];
  addForm.password = value;
  passwordForm.password = value;
  passwordForm.confirm = value;
}

async function setStatus(user: AdminUser, status: 'active' | 'disabled'): Promise<void> {
  try {
    await adminApi.setUserStatus(user.id, status);
    message.success(status === 'disabled' ? '用户已停用' : '用户已启用');
    // 停用会清空会话，服务端已同步退出所有设备
    patchUser(user.id, {
      status,
      ...(status === 'disabled' ? { sessionCount: 0, online: false, lastSeenAt: null } : {}),
    });
    adjustSummary({
      active: status === 'active' ? 1 : -1,
      disabled: status === 'disabled' ? 1 : -1,
      online: status === 'disabled' && user.online ? -1 : 0,
    });
    if (!matchesQuery({ ...user, status })) dropFromView([user.id]);
  } catch (error) {
    message.error(errorText(error));
  }
}

function confirmStatus(user: AdminUser): void {
  const disable = user.status === 'active';
  dialog.warning({
    title: disable ? '停用用户' : '启用用户',
    content: disable
      ? `停用「${user.username}」后，该用户会立即退出登录，且无法再登录。`
      : `恢复「${user.username}」的登录权限。`,
    positiveText: disable ? '停用' : '启用',
    negativeText: '取消',
    onPositiveClick: () => setStatus(user, disable ? 'disabled' : 'active'),
  });
}

function openPassword(user: AdminUser): void {
  passwordTarget.value = user;
  passwordForm.password = '';
  passwordForm.confirm = '';
  passwordOpen.value = true;
  passwordGuard.markClean();
}

async function submitPassword(): Promise<void> {
  const target = passwordTarget.value;
  if (!target) return;
  if (passwordForm.password.length < 6) {
    message.warning('新密码至少 6 位');
    return;
  }
  if (passwordForm.password !== passwordForm.confirm) {
    message.warning('两次输入的密码不一致');
    return;
  }
  busy.value = true;
  try {
    await adminApi.resetUserPassword(target.id, passwordForm.password);
    closePasswordNow();
    message.success('密码已重置，该用户已退出所有会话');
    patchUser(target.id, { sessionCount: 0, online: false, lastSeenAt: null });
    if (target.online) adjustSummary({ online: -1 });
  } catch (error) {
    message.error(errorText(error));
  } finally {
    busy.value = false;
  }
}

function confirmReset2fa(user: AdminUser): void {
  dialog.warning({
    title: '重置两步验证',
    content: `清除「${user.username}」的两步验证，并让该用户退出所有会话。`,
    positiveText: '重置',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await adminApi.resetUserTwoFactor(user.id);
        message.success('两步验证已重置');
        // 重置 2FA 会清空会话，服务端已同步退出所有设备
        patchUser(user.id, {
          twoFactorEnabled: false,
          sessionCount: 0,
          online: false,
          lastSeenAt: null,
        });
        if (user.online) adjustSummary({ online: -1 });
      } catch (error) {
        message.error(errorText(error));
      }
    },
  });
}

function confirmDelete(user: AdminUser): void {
  dialog.warning({
    title: '永久删除用户',
    content: `确定永久删除「${user.username}」吗？该用户的聊天、笔记、文件管理目录、书签等数据都会被删除，无法恢复。`,
    positiveText: '永久删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await adminApi.removeUser(user.id);
        message.success('用户已删除');
        removeUsers([user.id]);
      } catch (error) {
        message.error(errorText(error));
      }
    },
  });
}

async function loadUserSessions(): Promise<void> {
  const target = sessionTarget.value;
  if (!target) return;
  sessionsLoading.value = true;
  try {
    sessions.value = (await adminApi.userSessions(target.id)).items;
  } catch (error) {
    message.error(errorText(error));
  } finally {
    sessionsLoading.value = false;
  }
}

function openSessions(user: AdminUser): void {
  sessionTarget.value = user;
  sessions.value = [];
  sessionsOpen.value = true;
  void loadUserSessions();
}

function revokeUserSession(item: UserSession): void {
  const target = sessionTarget.value;
  if (!target) return;
  dialog.warning({
    title: '强制下线',
    content: `让「${item.device}」退出「${target.username}」的登录吗？`,
    positiveText: '下线',
    negativeText: '取消',
    onPositiveClick: async () => {
      sessionsBusy.value = true;
      try {
        await adminApi.revokeUserSession(target.id, item.id);
        message.success('设备已下线');
        await loadUserSessions();
      } catch (error) {
        message.error(errorText(error));
      } finally {
        sessionsBusy.value = false;
      }
    },
  });
}

function revokeAllUserSessions(): void {
  const target = sessionTarget.value;
  if (!target) return;
  dialog.warning({
    title: '全部强制下线',
    content: `让「${target.username}」的所有设备立即退出登录吗？`,
    positiveText: '全部下线',
    negativeText: '取消',
    onPositiveClick: async () => {
      sessionsBusy.value = true;
      try {
        const result = await adminApi.revokeUserSessions(target.id);
        message.success(`已下线 ${result.revoked} 台设备`);
        await loadUserSessions();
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

function batch(action: 'disable' | 'enable' | 'reset2fa' | 'delete'): void {
  const ids = [...selected.value];
  if (ids.length === 0) return;
  const labels = {
    disable: '停用',
    enable: '启用',
    reset2fa: '重置两步验证',
    delete: '永久删除',
  };
  dialog.warning({
    title: `批量${labels[action]}`,
    content:
      action === 'delete'
        ? `确定永久删除选中的 ${ids.length} 个用户吗？其数据和文件目录会一并删除，无法恢复。`
        : `确定对选中的 ${ids.length} 个用户执行「${labels[action]}」吗？`,
    positiveText: labels[action],
    negativeText: '取消',
    onPositiveClick: async () => {
      busy.value = true;
      try {
        const result = await adminApi.batchUsers(action, ids);
        const skipped = result.skipped.length;
        message.success(`已处理 ${result.updated} 个${skipped ? `，跳过 ${skipped} 个` : ''}`);
        if (skipped > 0) {
          message.warning(
            result.skipped
              .map((item) => item.reason)
              .slice(0, 3)
              .join('；'),
          );
        }
        const skippedIds = new Set(result.skipped.map((item) => item.id));
        const affected = ids.filter((id) => !skippedIds.has(id));
        if (action === 'delete') {
          removeUsers(affected);
        } else {
          const status = action === 'disable' ? 'disabled' : 'active';
          for (const id of affected) {
            const current = data.value?.items.find((user) => user.id === id);
            if (!current) continue;
            if (action === 'reset2fa') {
              patchUser(id, {
                twoFactorEnabled: false,
                sessionCount: 0,
                online: false,
                lastSeenAt: null,
              });
              if (current.online) adjustSummary({ online: -1 });
              continue;
            }
            // 停用会清空会话，服务端已同步退出所有设备
            patchUser(id, {
              status,
              ...(status === 'disabled'
                ? { sessionCount: 0, online: false, lastSeenAt: null }
                : {}),
            });
            adjustSummary({
              active: status === 'active' ? 1 : -1,
              disabled: status === 'disabled' ? 1 : -1,
              online: status === 'disabled' && current.online ? -1 : 0,
            });
            if (!matchesQuery({ ...current, status })) dropFromView([id]);
          }
        }
      } catch (error) {
        message.error(errorText(error));
      } finally {
        busy.value = false;
      }
    },
  });
}
</script>

<template>
  <div ref="root" class="users-admin" :class="{ compact }">
    <TopProgress :active="loading && items.length > 0" />
    <div class="toolbar">
      <div class="filters">
        <SearchInput
          v-model="query.q"
          placeholder="搜索用户名 / 昵称"
          :busy="loading"
          @search="applyFilters"
        />
        <NSelect
          :virtual-scroll="false"
          v-model:value="query.status"
          :options="statusOptions"
          @update:value="applyFilters"
        />
        <NSelect
          :virtual-scroll="false"
          v-model:value="query.role"
          :options="roleOptions"
          @update:value="applyFilters"
        />
        <NButton class="h-icon-btn" quaternary size="small" :loading="loading" @click="load">
          <template #icon><IconRefresh /></template>
        </NButton>
      </div>
      <NButton
        class="add-user-btn"
        type="primary"
        title="添加用户"
        aria-label="添加用户"
        @click="addUser"
      >
        <template #icon><IconPlus /></template>
        <span class="add-text">添加用户</span>
      </NButton>
    </div>

    <p v-if="data" class="summary">
      共 {{ data.total }} 人 · 启用 {{ data.summary.active }} · 停用 {{ data.summary.disabled }} ·
      在线
      {{ data.summary.online }}
    </p>

    <div class="table-wrap">
      <div class="table-scroll">
        <div class="user-table">
          <div class="table-head">
            <NCheckbox
              :checked="allChecked"
              :indeterminate="!allChecked && selected.size > 0"
              @update:checked="toggleAll"
            />
            <span>用户</span>
            <span>角色</span>
            <span>状态</span>
            <span>2FA</span>
            <span>会话 / 活跃</span>
            <span>操作</span>
          </div>

          <VirtualList
            ref="listRef"
            class="user-list"
            :items="items"
            :item-size="userItemSize"
            item-resizable
            :height="listHeight"
            key-field="id"
            :has-more="Boolean(nextCursor)"
            :loading-more="loadingMore"
            :load-error="listError"
            @load-more="loadMore"
          >
            <template #default="{ item: user }">
              <div
                class="user-row"
                :class="{ disabled: user.status === 'disabled' }"
                @click="onRowClick(user, $event)"
              >
                <span class="select-cell" @click.capture="onSelectClick(user, $event)">
                  <NCheckbox
                    :checked="selected.has(user.id)"
                    :disabled="!canManage(user)"
                    @update:checked="toggle(user.id)"
                  />
                </span>

                <div class="user-main">
                  <div class="avatar" :class="{ 'h-avatar-transparent': showAvatar(user.avatar) }">
                    <img
                      v-if="showAvatar(user.avatar)"
                      :src="avatarThumb(user.avatar)"
                      alt=""
                      loading="lazy"
                      decoding="async"
                      @error="markImageFailed(user.avatar)"
                    />
                    <span v-else>{{ initial(user.displayName || user.username) }}</span>
                  </div>
                  <div class="user-name">
                    <strong>
                      <HighlightText :text="user.displayName || user.username" :query="query.q" />
                    </strong>
                    <span
                      >@<HighlightText :text="user.username" :query="query.q" /> · 创建于
                      {{ formatTime(user.createdAt) }}</span
                    >
                  </div>
                  <i v-if="user.online" class="online-dot" title="在线" />
                </div>

                <span class="badge" :class="user.role">{{ roleLabel(user.role) }}</span>
                <span class="badge" :class="user.status">{{
                  user.status === 'active' ? '启用' : '停用'
                }}</span>
                <span class="badge" :class="{ on: user.twoFactorEnabled }">
                  {{ user.twoFactorEnabled ? '已开' : '未开' }}
                </span>
                <span class="session"
                  >{{ user.sessionCount }} 个 / {{ formatTime(user.lastSeenAt) }}</span
                >

                <div class="row-actions">
                  <NButton
                    text
                    size="tiny"
                    :disabled="isSelf(user) || !canManage(user)"
                    @click="confirmStatus(user)"
                  >
                    {{ user.status === 'active' ? '停用' : '启用' }}
                  </NButton>
                  <NButton
                    text
                    size="tiny"
                    :disabled="isSelf(user) || !canManage(user)"
                    @click="openPassword(user)"
                  >
                    重置密码
                  </NButton>
                  <NButton
                    text
                    size="tiny"
                    :disabled="isSelf(user) || !canManage(user)"
                    @click="confirmReset2fa(user)"
                  >
                    重置 2FA
                  </NButton>
                  <NButton
                    text
                    size="tiny"
                    :disabled="isSelf(user) || !canManage(user)"
                    @click="openSessions(user)"
                  >
                    登录设备
                  </NButton>
                  <NButton
                    v-if="isSuper && user.role !== 'superadmin'"
                    text
                    size="tiny"
                    @click="changeRole(user)"
                  >
                    {{ user.role === 'admin' ? '降为成员' : '设为管理员' }}
                  </NButton>
                  <NButton
                    v-if="isSuper && user.role === 'admin' && !isSelf(user)"
                    text
                    size="tiny"
                    @click="openTransfer(user)"
                  >
                    移交
                  </NButton>
                  <NButton
                    text
                    size="tiny"
                    type="error"
                    :disabled="isSelf(user) || !canManage(user)"
                    @click="confirmDelete(user)"
                  >
                    删除
                  </NButton>
                </div>
              </div>
            </template>

            <template #empty>
              <ListSkeleton v-if="loading" variant="list" :count="8" />
              <CatEmpty v-else size="sm" text="没有匹配的用户" hint="试试用户名、昵称或角色筛选" />
            </template>
          </VirtualList>
        </div>
      </div>
    </div>

    <SelectionBar
      v-if="selected.size > 0"
      :count="selected.size"
      unit="人"
      class="batch-bar"
      :show-select-all="false"
      @clear="clearSelection"
    >
      <NButton size="tiny" @click="batch('disable')">停用</NButton>
      <NButton size="tiny" @click="batch('enable')">启用</NButton>
      <NButton size="tiny" @click="batch('reset2fa')">重置 2FA</NButton>
      <NButton size="tiny" type="error" ghost @click="batch('delete')">删除</NButton>
    </SelectionBar>

    <FormDialog
      :show="addOpen"
      title="添加用户"
      width="sm"
      @mask-click="confirmAddMask"
      @esc="closeAddNow"
      @update:show="(value) => !value && closeAddNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="用户名" required>
          <NInput v-model:value="addForm.username" placeholder="字母、数字、下划线，2-32 位" />
        </FormField>
        <FormField label="昵称（可选）">
          <NInput v-model:value="addForm.displayName" />
        </FormField>
        <FormField label="初始密码" required>
          <NInput v-model:value="addForm.password" type="password" show-password-on="click" />
        </FormField>
        <FormField label="角色">
          <NSelect
            :virtual-scroll="false"
            v-model:value="addForm.role"
            :options="[
              { label: '成员', value: 'member' },
              ...(isSuper ? [{ label: '管理员', value: 'admin' }] : []),
            ]"
          />
        </FormField>
        <NButton size="small" quaternary @click="randomPassword">生成随机密码</NButton>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="创建"
          :loading="busy"
          @cancel="closeAddNow()"
          @submit="submitAdd"
        />
      </template>
    </FormDialog>

    <FormDialog
      :show="passwordOpen"
      :title="`重置密码 · ${passwordTarget?.username ?? ''}`"
      width="sm"
      @mask-click="confirmPasswordMask"
      @esc="closePasswordNow"
      @update:show="(value) => !value && closePasswordNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="重置密码" hint="重置后该用户会退出所有设备，需要用新密码重新登录。">
          <NInput v-model:value="passwordForm.password" type="password" show-password-on="click" />
        </FormField>
        <FormField label="确认新密码" required>
          <NInput v-model:value="passwordForm.confirm" type="password" show-password-on="click" />
        </FormField>
        <NButton size="small" quaternary @click="randomPassword">生成随机密码</NButton>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="重置"
          :loading="busy"
          @cancel="closePasswordNow()"
          @submit="submitPassword"
        />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="sessionsOpen"
      :title="`登录设备 · ${sessionTarget?.username ?? ''}`"
      width="md"
      mask-closable
      close-on-esc
    >
      <p v-if="sessionsLoading" class="tip">加载中…</p>
      <CatEmpty
        v-else-if="sessions.length === 0"
        size="xs"
        text="没有在线设备"
        hint="其他设备登录后会出现在这里"
      />
      <div v-else class="session-list">
        <div v-for="item in sessions" :key="item.id" class="session-row">
          <span class="session-device">{{ item.mobile ? '手机' : '电脑' }}</span>
          <div class="session-main">
            <strong>{{ item.device }}</strong>
            <span>{{ item.ip }} · 最后活跃 {{ formatSessionTime(item.lastSeenAt) }}</span>
          </div>
          <NButton size="tiny" :loading="sessionsBusy" @click="revokeUserSession(item)">
            下线
          </NButton>
        </div>
      </div>
      <template #footer>
        <div class="dialog-actions">
          <NButton size="small" @click="sessionsOpen = false">关闭</NButton>
          <NButton
            v-if="sessions.length > 0"
            size="small"
            type="error"
            ghost
            :loading="sessionsBusy"
            @click="revokeAllUserSessions"
          >
            全部下线
          </NButton>
        </div>
      </template>
    </FormDialog>

    <FormDialog
      :show="transferOpen"
      title="转移超级管理员"
      width="sm"
      @mask-click="confirmTransferMask"
      @esc="closeTransferNow"
      @update:show="(value) => !value && closeTransferNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField
          label="转移对象"
          :hint="`你之后会降为管理员。需要验证当前密码${auth.user?.twoFactorEnabled ? '和两步验证码' : ''}。`"
        >
          <NInput :value="transferTarget?.displayName || transferTarget?.username || ''" readonly />
        </FormField>
        <FormField label="当前密码" required>
          <NInput v-model:value="transferForm.password" type="password" />
        </FormField>
        <FormField v-if="auth.user?.twoFactorEnabled" label="两步验证码">
          <NInput v-model:value="transferForm.code" maxlength="6" placeholder="6 位数字" />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="确认转移"
          :loading="transferring"
          @cancel="closeTransferNow()"
          @submit="submitTransfer"
        />
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.users-admin {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  padding-bottom: 3rem;
}

.toolbar,
.filters,
.dialog-actions {
  display: flex;
  gap: 0.5rem;
  align-items: center;
}

.toolbar {
  flex-wrap: wrap;
  justify-content: space-between;
}

.filters {
  flex: 1;
  flex-wrap: wrap;
  min-width: 0;
}

.filters .h-search {
  flex: 1;
  min-width: 12rem;
}

.filters .n-select {
  width: 7.5rem;
}

.users-admin.compact .add-text {
  display: none;
}

.users-admin.compact .add-user-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 2rem;
  min-width: 2rem;
  padding: 0;
}

.users-admin.compact .add-user-btn :deep(.n-button__content) {
  display: none;
}

.users-admin.compact .add-user-btn :deep(.n-button__icon) {
  margin: 0;
}

.summary {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.table-wrap {
  overflow: hidden;
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.table-scroll {
  overflow-x: auto;
}

.user-table {
  width: 100%;
  min-width: 56rem;
}

.table-head,
.user-row {
  display: grid;
  grid-template-columns: 1.5rem minmax(13rem, 1.5fr) 4.5rem 4rem 3.5rem 8.5rem minmax(12rem, 1.4fr);
  gap: 0.5rem;
  align-items: center;
  padding: 0.5rem 0.625rem;
}

.table-head {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-bottom: 1px solid var(--h-border);
}

.user-row {
  border-bottom: 1px solid var(--h-border);
}

.user-row:last-child {
  border-bottom: 0;
}

.user-row:hover {
  background: var(--h-hover);
}

.user-row.disabled {
  opacity: 0.6;
}

.select-cell {
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 0;
}

.user-main {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
}

.avatar {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  overflow: hidden;
  font-size: 0.625rem;
  color: #fff;
  background: linear-gradient(140deg, var(--h-primary), #6366f1);
  border-radius: 0.5rem;
}

.avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.user-name {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.user-name strong {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-strong);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.user-name span {
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.online-dot {
  flex-shrink: 0;
  width: 0.375rem;
  height: 0.375rem;
  background: var(--h-success);
  border-radius: 50%;
}

.badge {
  justify-self: start;
  padding: 0.0625rem 0.3125rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.badge.admin {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
}

.badge.superadmin {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
  border-color: color-mix(in oklab, var(--h-warning) 40%, transparent);
}

.badge.active,
.badge.on {
  color: var(--h-success);
  border-color: color-mix(in oklab, var(--h-success) 40%, transparent);
}

.badge.disabled {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 40%, transparent);
}

.session {
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 0.125rem 0.5rem;
}

.empty {
  padding: 2rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.batch-bar {
  position: sticky;
  bottom: 0;
  z-index: 5;
  padding: 0.5rem 0.75rem;
  box-shadow: 0 0.5rem 2rem rgba(0, 0, 0, 0.28);
}

.tip {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.session-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.session-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.5rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.session-device {
  flex-shrink: 0;
  padding: 0.125rem 0.375rem;
  font-size: 0.5625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.25rem;
}

.session-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.session-main strong {
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-strong);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.session-main span {
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (max-width: 720px) {
  .toolbar {
    align-items: stretch;
    flex-direction: column;
  }

  .filters {
    flex-wrap: wrap;
  }

  .filters .n-select {
    width: calc(50% - 0.25rem);
  }
}
</style>
