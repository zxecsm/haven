const PLAYABLE_VIDEO_EXTENSIONS = new Set(['mp4', 'm4v', 'webm', 'ogv']);

/** 浏览器能直接播放的视频格式才交给视频播放器 */
export function isPlayableVideo(name: string | null | undefined): boolean {
  if (!name) return false;
  const ext = name.split('.').pop()?.toLowerCase() ?? '';
  return PLAYABLE_VIDEO_EXTENSIONS.has(ext);
}
