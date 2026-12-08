import type { Component } from 'vue';

import IconArchive from '~icons/lucide/archive';
import IconFile from '~icons/lucide/file';
import IconFileCode from '~icons/lucide/file-code';
import IconFileJson from '~icons/lucide/file-json';
import IconFileText from '~icons/lucide/file-text';
import IconFilm from '~icons/lucide/film';
import IconFolder from '~icons/lucide/folder';
import IconImage from '~icons/lucide/image';
import IconMusic from '~icons/lucide/music';

const CODE_EXT = new Set([
  'js',
  'jsx',
  'ts',
  'tsx',
  'vue',
  'svelte',
  'go',
  'rs',
  'py',
  'java',
  'kt',
  'c',
  'h',
  'cpp',
  'hpp',
  'cs',
  'php',
  'rb',
  'lua',
  'sh',
  'bash',
  'sql',
  'html',
  'htm',
  'css',
  'scss',
  'less',
  'xml',
  'yml',
  'yaml',
  'toml',
  'ini',
  'conf',
]);

const IMAGE_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico', 'svg']);
const AUDIO_EXT = new Set(['mp3', 'wav', 'ogg', 'flac', 'm4a', 'aac']);
const VIDEO_EXT = new Set(['mp4', 'webm', 'mkv', 'mov']);
const ARCHIVE_EXT = new Set(['zip', 'rar', '7z', 'tar', 'gz', 'bz2', 'xz']);

export function fileIcon(name: string, kind: 'file' | 'dir', ext = ''): Component {
  if (kind === 'dir') return IconFolder;

  const suffix = ext || (name.includes('.') ? (name.split('.').pop()?.toLowerCase() ?? '') : '');

  if (IMAGE_EXT.has(suffix) || suffix === 'svg') return IconImage;
  if (AUDIO_EXT.has(suffix)) return IconMusic;
  if (VIDEO_EXT.has(suffix)) return IconFilm;
  if (ARCHIVE_EXT.has(suffix)) return IconArchive;
  if (suffix === 'json') return IconFileJson;
  if (CODE_EXT.has(suffix)) return IconFileCode;
  if (suffix === 'md' || suffix === 'markdown' || suffix === 'txt' || suffix === 'log') {
    return IconFileText;
  }

  return IconFile;
}

export function formatSize(bytes: number): string {
  if (bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value >= 10 || unit === 0 ? Math.round(value) : value.toFixed(1)} ${units[unit]}`;
}

export function formatDate(ms: number): string {
  const date = new Date(ms);
  return date.toLocaleString('zh-CN', {
    year: '2-digit',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}
