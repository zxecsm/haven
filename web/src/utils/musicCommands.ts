export type MusicCommand = 'previous' | 'next' | 'toggle' | 'volume-up' | 'volume-down';

type MusicCommandListener = (command: MusicCommand) => void;

const listeners = new Set<MusicCommandListener>();
let pending: MusicCommand | null = null;

/**
 * 音乐窗口未打开时先排队，等 MusicApp 挂载后立刻消费，
 * 这样媒体键/全局快捷键不会因为异步组件还没加载而丢失。
 */
export function sendMusicCommand(command: MusicCommand): void {
  if (listeners.size === 0) {
    pending = command;
    return;
  }
  for (const listener of listeners) listener(command);
}

export function onMusicCommand(listener: MusicCommandListener): () => void {
  listeners.add(listener);
  if (pending) {
    const command = pending;
    pending = null;
    listener(command);
  }
  return () => {
    listeners.delete(listener);
  };
}
