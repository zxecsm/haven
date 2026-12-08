let context: AudioContext | null = null;

/** 浏览器要求音频必须在用户手势之后才能播放，首次点击/按键时解锁 */
export function unlockNotificationSound(): void {
  try {
    if (!context) context = new AudioContext();
    if (context.state === 'suspended') void context.resume();
  } catch {
    // 浏览器不支持 AudioContext 时静默
  }
}

/** 短促的双音提示，不依赖外部音频文件 */
export function playNotificationSound(): void {
  try {
    if (!context) context = new AudioContext();
    if (context.state === 'suspended') void context.resume();

    const now = context.currentTime;
    const notes = [
      { frequency: 880, start: 0, duration: 0.16 },
      { frequency: 1318.5, start: 0.12, duration: 0.24 },
    ];

    for (const note of notes) {
      const oscillator = context.createOscillator();
      const gain = context.createGain();
      const start = now + note.start;
      const end = start + note.duration;

      oscillator.type = 'sine';
      oscillator.frequency.setValueAtTime(note.frequency, start);
      gain.gain.setValueAtTime(0.0001, start);
      gain.gain.exponentialRampToValueAtTime(0.12, start + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.0001, end);

      oscillator.connect(gain);
      gain.connect(context.destination);
      oscillator.start(start);
      oscillator.stop(end + 0.02);
    }
  } catch {
    // 音频播放失败不影响通知
  }
}
