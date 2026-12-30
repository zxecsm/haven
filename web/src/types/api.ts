import type { components } from '@/api/generated/schema';

type Schemas = components['schemas'];

/** 认证与用户基础类型直接引用 OpenAPI 生成的类型，保证前后端契约一致 */
export type UserRole = Schemas['User']['role'];
export type User = Schemas['User'];

/** 服务端运行时可调限制，供前端提示与前置校验使用 */
export type RuntimeLimits = Schemas['RuntimeLimits'];

/** RFC 9457 错误响应 */
export type ProblemDetails = Schemas['ProblemDetails'];

/** 游标分页的通用返回 */
export interface CursorPage<T> {
  items: T[];
  nextCursor: string | null;
}

export type NoteStatus = Schemas['NoteStatus'];
export type NoteSummary = Schemas['NoteSummary'];
export type NoteDetail = Schemas['NoteDetail'];
export type Notebook = Schemas['Notebook'];
export type NoteRevision = Schemas['NoteRevision'];
export type NoteRevisionDetail = Schemas['NoteRevisionDetail'];
export type NoteTreeFolder = Schemas['NoteTreeFolder'];
export type NoteTreeNote = Schemas['NoteTreeNote'];
export type NoteTreeResponse = Schemas['NoteTreeResponse'];
export type NoteTreeChildrenResponse = Schemas['NoteTreeChildrenResponse'];
export type NoteTreePathResponse = Schemas['NoteTreePathResponse'];
export type NoteStats = Schemas['NoteStats'];

/* ------------------------------- 文件 ------------------------------- */

export type FileEntry = Schemas['FileEntry'];
export type DirSizeResult = Schemas['DirSizeResult'];
export type FileListResult = Schemas['FileListResult'];

/** 搜索快照信息：一次扫描的目录树，可服务任意关键词 */
export type SearchSnapshotInfo = Schemas['SearchSnapshotInfo'];

export interface SearchScanResponse {
  snapshot?: SearchSnapshotInfo;
  task?: TaskView;
}

export type SearchPageResult = Schemas['SearchPageResult'];
export type FileTextResult = Schemas['FileTextResult'];

export type TaskStatus = Schemas['TaskStatus'];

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

export type FileFavorite = Schemas['FileFavorite'];
export type FileHistoryEntry = Schemas['FileHistoryEntry'];

export type ShareKind = Schemas['ShareKind'];

export type ShareItem = Schemas['ShareItem'];
export type ShareListResponse = Schemas['ShareListResponse'];

export type FileRevision = Schemas['FileRevision'];
export type FileRevisionDetail = Schemas['FileRevisionDetail'];
export type FileDraft = NonNullable<Schemas['FileDraft']>;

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

export type PublicBookmark = Schemas['PublicBookmark'];

export interface PublicBookmarkShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'bookmark_group' };
  group: { id: string; name: string; icon: string };
  groups: Array<{ id: string; name: string; parentId: string | null }>;
  total: number;
}

export type PublicBookmarkPage = Schemas['PublicBookmarkPage'];

export interface PublicPlaylistShare extends PublicShareBase {
  share: PublicShareBase['share'] & { kind: 'playlist' };
  playlist: {
    id: string;
    name: string;
    visibility: 'public' | 'private';
    trackCount: number;
    favorite: boolean;
    favoriteCount: number;
  };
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

export type TrashItem = Schemas['TrashItem'];
export type TrashListResult = Schemas['TrashListResult'];

/* ------------------------------- 书签 ------------------------------- */

export type BookmarkGroup = Schemas['BookmarkGroup'];
export type Bookmark = Schemas['Bookmark'];
export type BookmarkCounts = Schemas['BookmarkCounts'];
export type BookmarkTree = Schemas['BookmarkTree'];
export type BookmarkListResult = Schemas['BookmarkListResult'];

export type SearchEngine = Schemas['SearchEngine'];
export type SearchEngineListResult = Schemas['SearchEngineListResult'];
export type SearchHistoryEntry = Schemas['SearchHistoryEntry'];

export type BookmarkHistoryEntry = Schemas['BookmarkHistoryEntry'];
export type BookmarkTrashListResult = Schemas['BookmarkTrashListResult'];
export type SiteMetadata = Schemas['SiteMetadata'];

/* ------------------------------- 壁纸 ------------------------------- */

export type WallpaperVisibility = 'public' | 'private';

export type Wallpaper = Schemas['Wallpaper'];

/* ------------------------------- 音乐 ------------------------------- */

export type MusicVisibility = 'public' | 'private';

export type MusicTrack = Schemas['MusicTrack'];

export type MusicRepeat = 'off' | 'all' | 'one';

export type MusicPlaybackState = Schemas['MusicPlaybackState'];

export type MusicDevice = Schemas['MusicDevice'];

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

export type MusicPlaylist = Schemas['MusicPlaylist'];

/* ------------------------------- 聊天 ------------------------------- */

export type ChatUser = Schemas['ChatUser'];
export type FriendRelation = Schemas['FriendRelation'];
export type FriendSearchUser = Schemas['FriendSearchUser'];
/** 聊天里点开某人头像时展示的资料，附带与我的好友关系和单聊会话 */
export type ChatUserProfile = Schemas['ChatUserProfile'];
export type FriendRequest = Schemas['FriendRequest'];
export type FriendRequests = Schemas['FriendRequests'];
export type ChatConversation = Schemas['ChatConversation'];
export type ChatContact = ChatConversation;
export type ChatReplyTo = Schemas['ChatReplyTo'];
export type ChatMessage = Schemas['ChatMessage'];
export type ChatMemberUser = Schemas['ChatMemberUser'];
export type ChatMember = Schemas['ChatMember'];
export type GroupDetail = Schemas['GroupDetail'];
export type GroupMemberCandidate = ChatMemberUser;

/* ------------------------------- 通知 ------------------------------- */

export type AppNotification = Schemas['Notification'];
export type NotificationList = Schemas['NotificationList'];

export type UserSession = Schemas['UserSession'];
export type APIToken = Schemas['APIToken'];
export type APITokenCreateRequest = Schemas['APITokenCreateRequest'];
export type APITokenCreateResponse = Schemas['APITokenCreateResponse'];

/* ------------------------------ 管理后台 ------------------------------ */

export type AdminUser = Schemas['AdminUser'];
export type AdminUserList = Schemas['AdminUserList'];
export type UploadConfig = Schemas['UploadConfig'];
export type LimitsConfig = Schemas['LimitsConfig'];
export type RateLimitsConfig = Schemas['RateLimitsConfig'];
export type AdminConfig = Schemas['AdminConfig'];
export type AdminRuntimeInfo = Schemas['AdminRuntimeInfo'];
export type MetricSample = Schemas['AdminMetricSample'];
export type SystemOverview = Schemas['SystemOverview'];
export type AdminLogEntry = Schemas['AdminLogEntry'];
export type AdminLogResult = Schemas['AdminLogResult'];
export type AdminLogStats = Schemas['AdminLogStats'];

export type ForwardMethod = Schemas['ForwardMethod'];
export type ForwardContentType = Schemas['ForwardContentType'];
export type ForwardKind = Schemas['ForwardKind'];
export type NotificationForwardConfig = Schemas['NotificationForwardConfig'];
export type NotificationSettings = Schemas['NotificationSettings'];
export type ForwardTestResult = Schemas['ForwardTestResult'];

/* ------------------------------ 待办 ------------------------------ */

export type Reminder = Schemas['Reminder'];

/* -------------------------------- 图床 -------------------------------- */

export type HostedImage = Schemas['HostedImage'];

/* --------------------------------- SSH --------------------------------- */

export type SshGroup = Schemas['SshGroup'];
export type SshHost = Schemas['SshHost'];
/** 主机详情：编辑时回填用，包含解密后的全部凭据 */
export type SshHostDetail = Schemas['SshHostDetail'];
export type SshTree = Schemas['SshTree'];
export type SshQuickCommand = Schemas['SshQuickCommand'];
export type SshQuickGroup = Schemas['SshQuickGroup'];
export type SshExportHost = Schemas['SshExportHost'];
export type SshExportConfig = Schemas['SshExportConfig'];
export type SshImportResult = Schemas['SshImportResult'];
export type SshRemoteItem = Schemas['SshRemoteItem'];
export type SshSftpSession = Schemas['SshSFTPSession'];
