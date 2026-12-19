import { defineAsyncComponent, type Component } from 'vue';

import IconBookmark from '~icons/lucide/bookmark';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconImage from '~icons/lucide/image';
import IconImagePlus from '~icons/lucide/image-plus';
import IconFilm from '~icons/lucide/film';
import IconListTodo from '~icons/lucide/list-todo';
import IconMessageCircle from '~icons/lucide/message-circle';
import IconMusic from '~icons/lucide/music';
import IconNotebookPen from '~icons/lucide/notebook-pen';
import IconSearch from '~icons/lucide/search';
import IconSettings from '~icons/lucide/settings';
import IconShare2 from '~icons/lucide/share-2';
import IconSparkles from '~icons/lucide/sparkles';
import IconTerminal from '~icons/lucide/terminal';

export interface AppDefinition {
  title: string;
  /** inline SVG 图标组件（unplugin-icons），不要在 JS 里写 CSS 类名 */
  icon: Component;
  desktop: boolean;
  /** 全局快捷键字母（不带修饰键） */
  shortcut?: string;
  component: Component;
}

/**
 * 窗口应用注册表：替代 v1 的 webpack 多入口 + iframe。
 * 新增页面时只在这里加一行，窗口内就是普通 Vue 组件。
 * 对象顺序就是应用菜单的显示顺序：先日常使用，再内容管理，最后系统入口。
 */
const registry = {
  chat: {
    title: '聊天',
    icon: IconMessageCircle,
    desktop: true,
    shortcut: 'c',
    component: defineAsyncComponent(() => import('@/apps/chat/ChatApp.vue')),
  },
  notes: {
    title: '笔记',
    icon: IconNotebookPen,
    desktop: true,
    shortcut: 'n',
    component: defineAsyncComponent(() => import('@/apps/notes/NotesApp.vue')),
  },
  reminders: {
    title: '待办',
    icon: IconListTodo,
    desktop: true,
    shortcut: 'd',
    component: defineAsyncComponent(() => import('@/apps/reminders/RemindersApp.vue')),
  },
  search: {
    title: '搜索',
    icon: IconSearch,
    desktop: true,
    shortcut: 's',
    component: defineAsyncComponent(() => import('@/apps/search/SearchApp.vue')),
  },
  files: {
    title: '文件',
    icon: IconFolderOpen,
    desktop: true,
    shortcut: 'f',
    component: defineAsyncComponent(() => import('@/apps/files/FilesApp.vue')),
  },
  bookmarks: {
    title: '书签',
    icon: IconBookmark,
    desktop: true,
    shortcut: 'b',
    component: defineAsyncComponent(() => import('@/apps/bookmarks/BookmarksApp.vue')),
  },
  music: {
    title: '音乐',
    icon: IconMusic,
    desktop: true,
    shortcut: 'm',
    component: defineAsyncComponent(() => import('@/apps/music/MusicApp.vue')),
  },
  wallpapers: {
    title: '壁纸',
    icon: IconImage,
    desktop: true,
    shortcut: 'w',
    component: defineAsyncComponent(() => import('@/apps/wallpapers/WallpapersApp.vue')),
  },
  images: {
    title: '图床',
    icon: IconImagePlus,
    desktop: true,
    shortcut: 'p',
    component: defineAsyncComponent(() => import('@/apps/images/ImagesApp.vue')),
  },
  ssh: {
    title: '终端',
    icon: IconTerminal,
    desktop: true,
    shortcut: 't',
    component: defineAsyncComponent(() => import('@/apps/ssh/SshApp.vue')),
  },
  shares: {
    title: '分享',
    icon: IconShare2,
    desktop: true,
    shortcut: 'r',
    component: defineAsyncComponent(() => import('@/apps/shares/SharesApp.vue')),
  },
  video: {
    title: '视频',
    icon: IconFilm,
    desktop: false,
    component: defineAsyncComponent(() => import('@/apps/video/VideoPlayerApp.vue')),
  },
  welcome: {
    title: '欢迎',
    icon: IconSparkles,
    desktop: true,
    shortcut: 'h',
    component: defineAsyncComponent(() => import('@/apps/welcome/WelcomeApp.vue')),
  },
  settings: {
    title: '设置',
    icon: IconSettings,
    desktop: true,
    shortcut: 'o',
    component: defineAsyncComponent(() => import('@/apps/settings/SettingsApp.vue')),
  },
} satisfies Record<string, AppDefinition>;

/** 放宽到 AppDefinition：条目之间是否有 shortcut 不影响统一类型 */
export const appRegistry: Record<keyof typeof registry, AppDefinition> = registry;

export type AppKey = keyof typeof registry;
