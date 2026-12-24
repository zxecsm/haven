export type UserRole = 'superadmin' | 'admin' | 'member';

export interface User {
  id: string;
  username: string;
  displayName: string;
  role: UserRole;
  avatar: string;
  stealth: boolean;
  allowRemoteLogin: boolean;
  twoFactorEnabled: boolean;
  forwardEnabled: boolean;
  forwardUrl: string;
  createdAt: number;
  updatedAt: number;
}

/** 服务端运行时可调限制，供前端提示与前置校验使用 */
export interface RuntimeLimits {
  bulk: number;
  clipboardMaxMb: number;
  notificationsMax: number;
  tasksHistory: number;
  sshHosts: number;
  sshGroups: number;
  avatarMaxBytes: number;
  musicCoverMaxBytes: number;
}

/** RFC 9457 错误响应 */
export interface ProblemDetails {
  type: 'about:blank';
  title: string;
  status: number;
  detail?: string;
  instance?: string;
  code: string;
  requestId?: string;
}

/** 游标分页的通用返回 */
export interface CursorPage<T> {
  items: T[];
  nextCursor: string | null;
}

export type NoteStatus = 'active' | 'archived' | 'trashed';

export interface NoteSummary {
  id: string;
  title: string;
  excerpt: string;
  snippet: string | null;
  sortOrder: number;
  notebookId: string | null;
  /** 父笔记：非 null 表示这是树里的子页面 */
  parentNoteId: string | null;
  tags: string[];
  status: NoteStatus;
  createdAt: number;
  updatedAt: number;
  rank?: number;
}

export interface NoteDetail extends NoteSummary {
  content: string;
}

export interface Notebook {
  id: string;
  name: string;
  parentId: string | null;
  sortOrder: number;
  createdAt: number;
  updatedAt: number;
}

export interface NoteRevision {
  id: string;
  title: string;
  size: number;
  createdAt: number;
}

export interface NoteRevisionDetail extends NoteRevision {
  noteId: string;
  content: string;
}

/** 侧边栏树：文件夹 + 笔记的扁平数据，前端组树 */
export interface NoteTreeFolder {
  id: string;
  name: string;
  parentId: string | null;
  sortOrder: number;
  hasChildren?: boolean;
}

export interface NoteTreeNote {
  id: string;
  title: string;
  parentNoteId: string | null;
  notebookId: string | null;
  sortOrder: number;
  updatedAt: number;
  excerpt: string;
  hasChildren?: boolean;
}

export interface NoteTreeResponse {
  folders: NoteTreeFolder[];
  notes: NoteTreeNote[];
}

export interface NoteTreeChildrenResponse {
  folders: NoteTreeFolder[];
  notes: NoteTreeNote[];
  nextCursor: string | null;
}

export interface NoteTreePathResponse {
  folders: Array<{ id: string; name: string; parentId: string | null; sortOrder: number }>;
  notes: Array<{ id: string; title: string; parentNoteId: string | null }>;
}

/** 侧边栏底部统计：活跃笔记、未删除分类、回收站删除根数量 */
export interface NoteStats {
  notes: number;
  folders: number;
  trashed: number;
}

/* ------------------------------- 文件 ------------------------------- */

export interface FileEntry {
  name: string;
  path: string;
  kind: 'file' | 'dir';
  size: number;
  mtime: number;
  birthtime: number;
  ctime: number;
  mime: string;
  ext: string;
  isText: boolean;
  mode: string;
  modeText: string;
  uid: number;
  gid: number;
  nlink: number;
  isSymlink: boolean;
  hardLink: boolean;
  linkTarget?: string;
  linkTargetType: 'file' | 'dir' | 'unknown';
  linkExternal: boolean;
  wasSkipped?: boolean;
}

export interface DirSizeResult {
  path: string;
  size: number;
  files: number;
  dirs: number;
}

export interface FileListResult {
  path: string;
  parent: string | null;
  entries: FileEntry[];
  total: number;
  counts: { dirs: number; files: number };
  page: number;
  pageSize: number;
  rev: string;
  nextCursor: string | null;
}

/** 搜索快照信息：一次扫描的目录树，可服务任意关键词 */
export interface SearchSnapshotInfo {
  id: string;
  builtAt: number;
  /** 扫描到的条目数（不是匹配数） */
  total: number;
  truncated: boolean;
  /** 构建后文件又发生了变化 */
  stale: boolean;
}

export interface SearchScanResponse {
  snapshot?: SearchSnapshotInfo;
  task?: TaskView;
}

export interface SearchPageResult {
  items: FileEntry[];
  total: number;
  offset: number;
  limit: number;
  hasMore: boolean;
  snapshot: SearchSnapshotInfo;
}

export interface FileTextResult {
  path: string;
  content: string;
  mtime: number;
  size: number;
}

export type TaskStatus = 'queued' | 'running' | 'done' | 'error' | 'cancelled' | 'interrupted';

export interface TaskView {
  id: string;
  app: string;
  type: string;
  title: string;
  detail: string;
  status: TaskStatus;
  filesDone: number;
  filesTotal: number | null;
  bytesDone: number;
  bytesTotal: number | null;
  itemsDone: number;
  itemsTotal: number | null;
  error: string;
  hasResult: boolean;
  ephemeral: boolean;
  createdAt: number;
  startedAt: number | null;
  finishedAt: number | null;
}

export interface TaskDetail extends TaskView {
  result?: unknown;
}

export interface FileFavorite {
  id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  createdAt: number;
}

export interface FileHistoryEntry {
  id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  openedAt: number;
}

export type ShareKind = 'file' | 'dir' | 'note' | 'bookmark_group' | 'playlist' | 'notebook';

export interface ShareItem {
  id: string;
  kind: ShareKind;
  target: string;
  title: string;
  token: string;
  url: string;
  hasPassword: boolean;
  allowPrivateTracks: boolean;
  expiresAt: number | null;
  createdAt: number;
  lastAccessAt: number | null;
  views: number;
  downloads: number;
}

export interface ShareListResponse {
  items: ShareItem[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
  monthly: { used: number; limit: number };
}

export interface FileShare {
  id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  token: string;
  url: string;
  directUrl: string;
  expiresAt: number | null;
  createdAt: number;
  lastAccessAt: number | null;
  downloads: number;
}

export interface FileRevision {
  id: string;
  name: string;
  size: number;
  createdAt: number;
}

export interface FileRevisionDetail extends FileRevision {
  path: string;
  content: string;
}

export interface FileDraft {
  content: string;
  size: number;
  updatedAt: number;
}

export interface PublicShareEntry {
  name: string;
  relPath: string;
  kind: 'file' | 'dir';
  size: number;
  mtime: number;
  mime: string;
  ext: string;
}

export interface PublicShareOwner {
  displayName: string;
  username: string;
  avatar: string;
}

export interface PublicShareBase {
  share: {
    kind: ShareKind;
    title: string;
    expiresAt: number | null;
    createdAt: number;
    hasPassword: boolean;
  };
  owner: PublicShareOwner | null;
  viewerIsOwner: boolean;
}

export interface PublicFileShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'file' | 'dir' };
  path: string;
  entries: PublicShareEntry[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export interface PublicNoteShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'note' };
  note: {
    id: string;
    title: string;
    content: string;
    tags: string[];
    updatedAt: number;
  };
}

export interface PublicNotebookShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'notebook' };
  notebook: { id: string; name: string; updatedAt: number };
}

export interface PublicBookmark {
  id: string;
  title: string;
  url: string;
  description: string;
  tags: string[];
  iconUrl: string;
  createdAt: number;
}

export interface PublicBookmarkShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'bookmark_group' };
  group: { id: string; name: string; icon: string };
  groups: Array<{ id: string; name: string; parentId: string | null }>;
  total: number;
}

export interface PublicBookmarkPage {
  items: PublicBookmark[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export interface PublicPlaylistShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'playlist' };
  playlist: { id: string; name: string; visibility: 'public' | 'private'; trackCount: number };
  tracks: Array<{
    id: string;
    title: string;
    artist: string;
    album: string;
    duration: number;
    hasLyrics: boolean;
    hasVideo: boolean;
    videoSize: number;
    coverUrl: string;
    streamUrl: string;
    videoUrl: string;
  }>;
}

export type PublicShareInfo =
  | PublicFileShare
  | PublicNoteShare
  | PublicBookmarkShare
  | PublicPlaylistShare
  | PublicNotebookShare;

export interface TrashItem {
  id: string;
  name: string;
  originalPath: string;
  kind: 'file' | 'dir';
  size: number;
  deletedAt: number;
}

export interface TrashListResult {
  items: TrashItem[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

/* ------------------------------- 书签 ------------------------------- */

export interface BookmarkGroup {
  id: string;
  name: string;
  parentId: string | null;
  icon: string;
  sortOrder: number;
}

export interface Bookmark {
  id: string;
  title: string;
  url: string;
  icon: string;
  description: string;
  tags: string[];
  groupId: string | null;
  sortOrder: number;
  deletedAt: number | null;
  createdAt: number;
  updatedAt: number;
}

export interface BookmarkCounts {
  all: number;
  ungrouped: number;
  trash: number;
  missingIcons: number;
  byGroup: Record<string, number>;
}

export interface BookmarkTree {
  groups: BookmarkGroup[];
  counts: BookmarkCounts;
}

export interface BookmarkListResult {
  items: Bookmark[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
  counts: BookmarkCounts;
}

export interface SearchEngine {
  id: string;
  name: string;
  letter: string;
  color: string;
  url: string;
  icon: string;
  sortOrder: number;
}

export interface SearchEngineListResult {
  items: SearchEngine[];
  currentEngineId: string | null;
  /** 服务端当前配置的数量上限 */
  limits?: { engines: number; history: number };
}

export interface SearchHistoryEntry {
  id: string;
  query: string;
  engineId: string | null;
  engineName: string;
  /** search = 用搜索引擎搜的；url = 直接打开的网址 */
  kind: 'search' | 'url';
  time: number;
}

export interface BookmarkHistoryEntry {
  bookmarkId: string;
  title: string;
  url: string;
  icon: string;
  openedAt: number;
}

export interface BookmarkTrashListResult {
  items: Bookmark[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export interface SiteMetadata {
  url: string;
  title: string;
  description: string;
  siteName: string;
  icon: string;
}

/* ------------------------------- 壁纸 ------------------------------- */

export type WallpaperVisibility = 'public' | 'private';

export interface Wallpaper {
  id: string;
  title: string;
  type: 'desktop' | 'mobile';
  width: number;
  height: number;
  size: number;
  visibility: WallpaperVisibility;
  ownerId: string;
  ownerName: string;
  ownerUsername: string;
  favorite: boolean;
  favoriteCount: number;
  createdAt: number;
  updatedAt: number;
  url: string;
  thumbUrl: string;
}

/* ------------------------------- 音乐 ------------------------------- */

export type MusicVisibility = 'public' | 'private';

export interface MusicTrack {
  id: string;
  title: string;
  artist: string;
  album: string;
  duration: number;
  favorite: boolean;
  visibility: MusicVisibility;
  ownerId: string;
  ownerName: string;
  ownerUsername: string;
  size: number;
  createdAt: number;
  hasLyrics: boolean;
  hasVideo: boolean;
  videoSize: number;
  streamUrl: string;
  videoUrl: string;
  coverUrl: string;
  lyrics?: string;
}

export type MusicRepeat = 'off' | 'all' | 'one';

export interface MusicPlaybackState {
  track: MusicTrack | null;
  queue: MusicTrack[];
  position: number;
  playing: boolean;
  repeat: MusicRepeat;
  shuffle: boolean;
  deviceId: string;
  deviceName: string;
  updatedAt: number;
  serverNow: number;
}

export interface MusicDevice {
  id: string;
  name: string;
  volume: number;
  rate: number;
}

export type MusicRemoteCommand =
  | { type: 'play' | 'pause' | 'toggle' | 'next' | 'previous' | 'sync' }
  | {
      type: 'playTrack';
      trackId: string;
      queue?: string[];
      /** 服务端下发到目标端时附带的完整队列曲目 */
      queueTracks?: MusicTrack[];
    }
  | { type: 'seek'; position: number }
  | { type: 'volume'; volume: number }
  | { type: 'rate'; rate: number }
  | { type: 'repeat'; repeat: MusicRepeat }
  | { type: 'shuffle'; shuffle: boolean }
  | { type: 'playMode'; repeat: MusicRepeat; shuffle: boolean };

export interface MusicPlaylist {
  id: string;
  name: string;
  visibility: MusicVisibility;
  ownerId: string;
  ownerName: string;
  ownerUsername: string;
  trackCount: number;
  favorite: boolean;
  favoriteCount: number;
  coverUrl: string;
  createdAt: number;
  updatedAt: number;
}

/* ------------------------------- 聊天 ------------------------------- */

export interface ChatUser {
  id: string;
  username: string;
  displayName: string;
  avatar: string;
  online: boolean;
}

export type FriendRelation = 'friend' | 'pending_out' | 'pending_in' | 'none';

export interface FriendSearchUser extends ChatUser {
  relation: FriendRelation;
  requestId: string | null;
}

/** 聊天里点开某人头像时展示的资料，附带与我的好友关系和单聊会话 */
export interface ChatUserProfile extends FriendSearchUser {
  self: boolean;
  conversationId: string | null;
}

export interface FriendRequest {
  id: string;
  user: ChatUser;
  createdAt: number;
}

export interface FriendRequests {
  incoming: FriendRequest[];
  outgoing: FriendRequest[];
}

export interface ChatConversation {
  id: string;
  type: 'direct' | 'group';
  name: string;
  displayName: string;
  nickname: string;
  groupNickname: string;
  remark: string;
  username: string;
  avatar: string;
  peerId: string;
  self: boolean;
  online: boolean;
  muted: boolean;
  pinned: boolean;
  unread: number;
  draft: string;
  lastMessage: ChatMessage | null;
  memberCount: number;
  role: 'owner' | 'admin' | 'member';
  announcement: string;
  ownerId: string;
  createdAt: number;
  updatedAt: number;
}

export type ChatContact = ChatConversation;

export interface ChatReplyTo {
  id: string;
  fromId: string;
  fromName: string;
  fromAvatar: string;
  type: 'text' | 'image' | 'file' | 'voice' | 'system';
  preview: string;
  /** 原消息已被撤回 */
  recalled: boolean;
  /** 原消息在当前查看者的可见范围内 */
  available: boolean;
  createdAt: number;
}

export interface ChatMessage {
  id: string;
  conversationId: string;
  fromId: string;
  fromName: string;
  fromAvatar: string;
  type: 'text' | 'image' | 'file' | 'voice' | 'system';
  content: string;
  fileUrl: string;
  /** 图片缩略图；非图片为空 */
  thumbUrl: string;
  /** 附件大小（字节） */
  size: number;
  name: string;
  duration: number;
  replyTo: ChatReplyTo | null;
  createdAt: number;
  mine: boolean;
}

export interface ChatMemberUser {
  id: string;
  username: string;
  displayName: string;
  avatar: string;
  online: boolean;
}

export interface ChatMember {
  userId: string;
  username: string;
  displayName: string;
  nickname: string;
  avatar: string;
  online: boolean;
  role: 'owner' | 'admin' | 'member';
  joinedAt: number;
}

export interface GroupDetail {
  conversation: ChatConversation;
  members: ChatMember[];
  maxMembers: number;
}

export type GroupMemberCandidate = ChatMemberUser;

/* ------------------------------- 通知 ------------------------------- */

export interface AppNotification {
  id: string;
  kind: string;
  title: string;
  body: string;
  app: string;
  payload: Record<string, unknown>;
  refType: string;
  refId: string;
  readAt: number | null;
  createdAt: number;
  updatedAt: number;
}

export interface NotificationList {
  items: AppNotification[];
  unread: number;
  hasMore: boolean;
  nextCursor: string | null;
}

export interface UserSession {
  id: string;
  current: boolean;
  browser: string;
  os: string;
  device: string;
  mobile: boolean;
  ip: string;
  createdAt: number;
  lastSeenAt: number;
  expiresAt: number;
}

/* ------------------------------ 管理后台 ------------------------------ */

export interface AdminUser extends Pick<
  User,
  | 'id'
  | 'username'
  | 'displayName'
  | 'role'
  | 'avatar'
  | 'twoFactorEnabled'
  | 'createdAt'
  | 'updatedAt'
> {
  status: 'active' | 'disabled';
  sessionCount: number;
  lastSeenAt: number | null;
  online: boolean;
}

export interface AdminUserList {
  items: AdminUser[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
  summary: {
    total: number;
    active: number;
    disabled: number;
    admins: number;
    online: number;
  };
}

export interface UploadConfig {
  fileManager: number;
  chatImage: number;
  chatVoice: number;
  chatFile: number;
  imageHost: number;
  wallpaper: number;
  avatar: number;
  music: number;
  musicCover: number;
  musicVideo: number;
}

export interface LimitsConfig {
  pageSize: number;
  bulk: number;
  notes: { count: number; folders: number; depth: number; direct: number };
  bookmarks: { count: number; groups: number; depth: number };
  images: { count: number };
  wallpapers: { count: number };
  music: {
    tracks: number;
    playlists: number;
    playlistTracks: number;
    favorites: number;
    favoritePlaylists: number;
  };
  reminders: { pending: number; total: number };
  ssh: {
    hosts: number;
    groups: number;
    groupDepth: number;
    quickGroups: number;
    quickCommandsPerGroup: number;
    quickCommandsTotal: number;
  };
  friends: { max: number };
  chat: { groupMembers: number; groups: number };
  search: { engines: number; history: number };
  files: {
    favorites: number;
    history: number;
    textFileMb: number;
    offlineDownloadGb: number;
    scanFiles: number;
    scanErrors: number;
    searchEntries: number;
    searchDepth: number;
    searchSnapshotTtlSec: number;
    searchSnapshotsPerUser: number;
  };
  shares: { maxExpireDays: number };
  clipboard: { maxMb: number };
  notifications: { max: number };
  tasks: { history: number };
}

export interface RateLimitsConfig {
  apiPerMinute: number;
  authPasswordlessPerMinute: number;
  bookmarkMetadataPerMinute: number;
  bookmarkIconPerMinute: number;
  searchIconPerMinute: number;
  shareUnlockPerMinute: number;
  sshTestPerMinute: number;
  forwardTestPerMinute: number;
}

export interface AdminConfig {
  allowRegister: boolean;
  files: { allowConfigDir: boolean };
  uploads: UploadConfig;
  sessions: { ttlDays: number; maxPerUser: number; maxLifetimeDays: number };
  security: { loginWindowMinutes: number; loginMaxAttempts: number };
  shares: { monthlyLimit: number };
  logs: { retentionDays: number; maxFileMb: number };
  notifications: { forwardRetries: number };
  limits: LimitsConfig;
  rateLimits: RateLimitsConfig;
  runtime: {
    logLevel: 'trace' | 'debug' | 'info' | 'warn' | 'error' | 'fatal' | 'silent';
    cookieSecure: 'auto' | 'always' | 'never';
    trustProxy: string;
  };
  customHead: string;
  customBody: string;
  publicApi: {
    enabled: boolean;
    tokenPrefix: string;
    hasToken: boolean;
    allowAnonymous: boolean;
    rateLimitPerMinute: number;
    randomWallpaper: boolean;
    favicon: boolean;
  };
  secretKeyId: string;
}

export interface AdminRuntimeInfo {
  node: string;
  nodeEnv: string;
  host: string;
  port: number;
  dataDir: string;
  publicDir: string;
  pid: number;
  uptime: number;
  startedAt: number;
  restartEnabled: boolean;
}

export interface MetricSample {
  time: number;
  cpu: number;
  memory: number;
  hostCpu: number;
  hostMemory: number;
  hostSwap: number;
  disk: number;
  requests: number;
  errors: number;
}

export interface SystemOverview {
  generatedAt: number;
  server: {
    hostname: string;
    platform: string;
    distro: string;
    release: string;
    kernel: string;
    arch: string;
    node: string;
    version: string;
    env: string;
    pid: number;
    uptime: number;
    startedAt: number;
    dataDir: string;
  };
  process: {
    cpu: number;
    rss: number;
    heapUsed: number;
    heapTotal: number;
    external: number;
    arrayBuffers: number;
  };
  host: {
    cpu: { model: string; cores: number; usage: number; load: number[] };
    memory: {
      total: number;
      free: number;
      used: number;
      usage: number;
      swapTotal: number;
      swapUsed: number;
      swapFree: number;
      swapUsage: number;
    };
  };
  disk: { path: string; total: number; free: number; used: number; usage: number } | null;
  database: {
    fileSize: number;
    walSize: number;
    pageCount: number;
    pageSize: number;
    freePages: number;
  };
  app: {
    users: { total: number; active: number; disabled: number; admins: number };
    onlineUsers: number;
    connections: number;
    sessions: number;
    notes: number;
    notesTrashed: number;
    notebooks: number;
    images: number;
    imagesTrashed: number;
    bookmarks: number;
    bookmarkGroups: number;
    bookmarksTrashed: number;
    musicTracks: number;
    musicPlaylists: number;
    musicTracksTrashed: number;
    musicPlaylistsTrashed: number;
    wallpapers: number;
    wallpapersTrashed: number;
    shares: number;
    remindersPending: number;
    remindersCompleted: number;
    notifications: number;
    tasksRunning: number;
    tasksQueued: number;
    tasksDone: number;
    tasksFailed: number;
    libraryBlobs: number;
    libraryBytes: number;
    libraryReclaimableBlobs: number;
    libraryReclaimableBytes: number;
  };
  requests: {
    startedAt: number;
    total: number;
    inFlight: number;
    status2xx: number;
    status3xx: number;
    status4xx: number;
    status5xx: number;
    errorRate: number;
    avgMs: number;
    p95Ms: number;
  };
  series: MetricSample[];
  logs: { files: number; size: number; errors1h: number; errors24h: number };
}

export interface AdminLogEntry {
  id: string;
  time: number;
  level: string;
  msg: string;
  requestId?: string;
  userId?: string;
  device?: string;
  userAgent?: string;
  method?: string;
  url?: string;
  status?: number;
  durationMs?: number;
  data: Record<string, unknown>;
}

export interface AdminLogResult {
  items: AdminLogEntry[];
  hasMore: boolean;
  nextBefore: number | null;
}

export interface AdminLogStats {
  files: number;
  size: number;
  errors1h: number;
  errors24h: number;
}

export type ForwardMethod = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
export type ForwardContentType =
  'application/json' | 'application/x-www-form-urlencoded' | 'text/plain';
export type ForwardKind = 'chat' | 'reminder' | 'friend' | 'presence' | 'task' | 'external';

export interface NotificationForwardConfig {
  enabled: boolean;
  method: ForwardMethod;
  url: string;
  headers: Record<string, string>;
  body: string;
  contentType: ForwardContentType;
  kinds: ForwardKind[];
}

export interface NotificationSettings {
  forward: NotificationForwardConfig;
  receive: {
    enabled: boolean;
    token: string;
  };
}

export interface ForwardTestResult {
  ok: boolean;
  status: number;
  durationMs: number;
  response: string;
  attempts: number;
}

/* ------------------------------ 待办 ------------------------------ */

export interface Reminder {
  id: string;
  title: string;
  note: string;
  dueAt: number | null;
  remindAt: number | null;
  doneAt: number | null;
  pinned: boolean;
  createdAt: number;
  updatedAt: number;
}

/* -------------------------------- 图床 -------------------------------- */

export interface HostedImage {
  id: string;
  title: string;
  width: number;
  height: number;
  size: number;
  mime: string;
  createdAt: number;
  url: string;
  thumbUrl: string;
  markdown: string;
  html: string;
}

/* --------------------------------- SSH --------------------------------- */

export interface SshGroup {
  id: string;
  parentId: string | null;
  name: string;
  sortOrder: number;
}

export interface SshHost {
  id: string;
  groupId: string | null;
  title: string;
  host: string;
  port: number;
  username: string;
  authType: 'password' | 'key';
  hasSecret: boolean;
  createdAt: number;
  updatedAt: number;
}

/** 主机详情：编辑时回填用，包含解密后的全部凭据 */
export interface SshHostDetail extends SshHost {
  password: string;
  privateKey: string;
  passphrase: string;
}

export interface SshTree {
  groups: SshGroup[];
  hosts: SshHost[];
}

export interface SshQuickCommand {
  id: string;
  groupId: string;
  title: string;
  command: string;
  enter: boolean;
  sortOrder: number;
}

export interface SshQuickGroup {
  id: string;
  title: string;
  isDefault: boolean;
  sortOrder: number;
  commands: SshQuickCommand[];
}

export interface SshExportHost {
  title: string;
  host: string;
  port: number;
  username: string;
  authType: 'password' | 'key';
  password?: string;
  privateKey?: string;
  passphrase?: string;
  groupPath: string[];
  sortOrder: number;
}

export interface SshExportConfig {
  format: 'haven-ssh';
  version: 1;
  exportedAt: string;
  hosts?: {
    groups: Array<{ name: string; path: string[]; sortOrder: number }>;
    items: SshExportHost[];
  };
  quickCommands?: {
    groups: Array<{
      title: string;
      isDefault: boolean;
      sortOrder: number;
      commands: Array<{ title: string; command: string; enter: boolean; sortOrder: number }>;
    }>;
  };
}

export interface SshImportResult {
  groupsCreated: number;
  hostsImported: number;
  hostsSkipped: number;
  quickGroupsCreated: number;
  commandsImported: number;
  commandsSkipped: number;
}

export interface SshRemoteItem {
  name: string;
  type: 'dir' | 'file';
  fileType: 'dir' | 'file' | 'symlink';
  size: number;
  mtime: number;
  mode: string;
  modeText: string;
  uid: number;
  gid: number;
  nlink: number;
  hardLink: boolean;
  linkTarget?: string;
  linkTargetType?: 'dir' | 'file' | 'unknown';
  linkBroken?: boolean;
}

export interface SshSftpSession {
  id: string;
  home: string;
}
