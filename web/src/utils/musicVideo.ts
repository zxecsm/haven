const KB = 1024;
const MB = 1024 * KB;
const GB = 1024 * MB;

export const MUSIC_VIDEO_ACCEPT = 'video/mp4,video/webm,.mp4,.m4v,.webm';

const EXTENSIONS = new Set(['mp4', 'm4v', 'webm']);
const MIMES = new Set(['video/mp4', 'video/x-m4v', 'video/webm']);

/** maxBytes 来自服务端动态配置；为 0 时只校验格式，由服务端最终兜底 */
export function validateMusicVideoFile(file: File, maxBytes = 0): string | null {
  const ext = file.name.split('.').pop()?.toLowerCase() ?? '';
  if (!EXTENSIONS.has(ext)) return 'MV 只支持 MP4 / WebM 格式';
  if (file.size <= 0) return 'MV 文件为空';
  if (maxBytes > 0 && file.size > maxBytes) {
    return `MV 不能超过 ${formatMusicVideoSize(maxBytes)}`;
  }

  const declared = file.type.split(';')[0]?.trim().toLowerCase() ?? '';
  if (declared && !MIMES.has(declared)) return 'MV 只支持 MP4 / WebM 格式';

  const expected = ext === 'webm' ? 'video/webm' : 'video/mp4';
  if (declared && (declared === 'video/webm') !== (expected === 'video/webm')) {
    return 'MV 扩展名与文件类型不一致';
  }

  const probe = document.createElement('video');
  if (probe.canPlayType(expected) === '') {
    return '当前浏览器不支持播放这种视频格式';
  }
  return null;
}

export function formatMusicVideoSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  if (bytes >= GB) return `${(bytes / GB).toFixed(bytes % GB === 0 ? 0 : 1)} GB`;
  if (bytes >= MB) return `${(bytes / MB).toFixed(bytes % MB === 0 ? 0 : 1)} MB`;
  return `${Math.max(1, Math.round(bytes / KB))} KB`;
}
