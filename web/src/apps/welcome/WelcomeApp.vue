<script setup lang="ts">
import IconArrowDown from '~icons/lucide/arrow-down';
import IconArrowLeft from '~icons/lucide/arrow-left';
import IconArrowRight from '~icons/lucide/arrow-right';
import IconArrowUp from '~icons/lucide/arrow-up';
import IconGithub from '~icons/lucide/github';
import IconHeart from '~icons/lucide/heart';
import IconKeyboard from '~icons/lucide/keyboard';
import IconLayers from '~icons/lucide/layers';
import IconLightbulb from '~icons/lucide/lightbulb';
import IconMinimize2 from '~icons/lucide/minimize-2';
import IconMousePointer2 from '~icons/lucide/mouse-pointer-2';
import IconMusic2 from '~icons/lucide/music-2';
import IconSmartphone from '~icons/lucide/smartphone';
import IconSparkles from '~icons/lucide/sparkles';
import IconWind from '~icons/lucide/wind';
import { computed } from 'vue';

import HavenLogo from '@/components/HavenLogo.vue';
import { appRegistry, type AppDefinition, type AppKey } from '@/desktop/registry';
import { useAuthStore } from '@/stores/auth';

const auth = useAuthStore();
const greetingName = computed(() => auth.user?.displayName ?? auth.user?.username ?? '朋友');

interface AppShortcut {
  key: AppKey;
  title: string;
  shortcut: string;
  icon: AppDefinition['icon'];
}

/** 从应用注册表生成快捷键列表，新增应用后这里会自动同步 */
const appShortcuts = computed<AppShortcut[]>(() =>
  (Object.keys(appRegistry) as AppKey[])
    .filter((key) => appRegistry[key].desktop && appRegistry[key].shortcut)
    .map((key) => ({
      key,
      title: appRegistry[key].title,
      shortcut: appRegistry[key].shortcut as string,
      icon: appRegistry[key].icon,
    })),
);

const features = [
  { title: '笔记', desc: 'Markdown 编辑、历史记录、分类与回收站。' },
  { title: '待办', desc: '期限提醒、置顶与完成记录，到点会提醒你。' },
  { title: '书签', desc: '分组整理网址，自动抓取站点图标和信息。' },
  { title: '文件', desc: '上传下载、在线预览与编辑、分享和回收站。' },
  { title: '音乐', desc: '歌曲、MV、歌单、歌词、收藏与远程设备控制。' },
  { title: '图床', desc: '图片管理、缩略图、公开直链与回收站。' },
  { title: '终端', desc: 'SSH 主机管理、在线终端、SFTP 和快捷命令。' },
  { title: '分享', desc: '把笔记、书签、歌单和文件生成可访问的分享链接。' },
  { title: '聊天与通知', desc: '站内聊天、外部推送与剪贴板同步。' },
  { title: '壁纸', desc: '为桌面和移动端分别设置喜欢的壁纸。' },
];

const gestures = [
  { key: 'up', label: '上滑', desc: '打开音乐', icon: IconArrowUp },
  { key: 'down', label: '下滑', desc: '打开壁纸', icon: IconArrowDown },
  { key: 'right', label: '右滑', desc: '打开应用启动器', icon: IconArrowRight },
  { key: 'left', label: '左滑', desc: '打开搜索', icon: IconArrowLeft },
];
</script>

<template>
  <div class="welcome-app">
    <div class="welcome-inner">
      <header class="hero">
        <div class="hero-main">
          <div class="hero-mark"><IconSparkles /></div>
          <p class="hero-kicker">欢迎来到 Haven</p>
          <h1 class="hero-title">你好，{{ greetingName }}</h1>
          <p class="hero-lead">
            一个安静、趁手的个人门户——书签、笔记、待办、文件、音乐、图床、终端和分享都收在同一处。把常用的东西留在桌面，剩下的交给快捷键和手势。
          </p>
          <p class="hero-tagline">像猫一样，把喜欢的东西一件件叼回窝里。</p>
          <div class="hero-badges">
            <span class="badge"><IconKeyboard /> 单键打开应用</span>
            <span class="badge"><IconMousePointer2 /> 桌面四向手势</span>
            <span class="badge"><IconMusic2 /> 媒体键与音乐控制</span>
          </div>
        </div>
        <HavenLogo class="hero-cat" />
      </header>

      <section class="card">
        <header class="card-head">
          <span class="card-icon"><IconSparkles /></span>
          <div>
            <h2>窝里有什么</h2>
            <p>打开一个应用就能开始用，窗口可以拖动、缩放、置顶，也可以固定在任务栏。</p>
          </div>
        </header>
        <div class="feature-grid">
          <article v-for="item in features" :key="item.title" class="feature">
            <h3>{{ item.title }}</h3>
            <p>{{ item.desc }}</p>
          </article>
        </div>
      </section>

      <section class="card">
        <header class="card-head">
          <span class="card-icon"><IconLightbulb /></span>
          <div>
            <h2>快速上手</h2>
            <p>桌面里藏着几个顺手的小动作，试一次就会记住。</p>
          </div>
        </header>
        <ul class="tip-list">
          <li>
            <span class="tip-icon"><IconMousePointer2 /></span>
            <span
              ><strong>点击桌面时钟</strong
              >，直接打开剪贴板面板；在界面上左键点击会冒出小爱心（可在任务栏外观设置里关闭）。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconWind /></span>
            <span
              ><strong>点击左下角的风车</strong
              >，从壁纸库里随机切换一张壁纸，风车转得越快说明正在切换。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconHeart /></span>
            <span
              ><strong>拖拽窗口标题栏</strong
              >移动窗口，双击标题栏最大化或还原，拖动窗口边缘调整大小。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconKeyboard /></span>
            <span
              ><strong>启动器搜索框</strong
              >支持应用名称，也可以直接输入快捷键字母；拖动任务栏上的窗口标签可以调整顺序，右键查看更多窗口操作。</span
            >
          </li>
        </ul>
      </section>

      <section class="card">
        <header class="card-head">
          <span class="card-icon"><IconKeyboard /></span>
          <div>
            <h2>快捷键</h2>
            <p>在桌面空白处、没有弹窗且没有在输入框里打字时生效，避免误触。</p>
          </div>
        </header>

        <div class="subhead">应用快捷键</div>
        <div class="app-key-grid">
          <div v-for="app in appShortcuts" :key="app.key" class="app-key-item">
            <span class="app-key-glyph"><component :is="app.icon" /></span>
            <span class="app-key-title">{{ app.title }}</span>
            <kbd class="kbd">{{ app.shortcut.toUpperCase() }}</kbd>
          </div>
        </div>

        <div class="subhead">全局操作</div>
        <ul class="key-list">
          <li>
            <span class="key-group"><kbd class="kbd">A</kbd></span>
            <span class="key-desc">打开 / 关闭应用启动器</span>
          </li>
          <li>
            <span class="key-group"><kbd class="kbd">X</kbd></span>
            <span class="key-desc">关闭全部窗口</span>
          </li>
          <li>
            <span class="key-group"><kbd class="kbd">Q</kbd></span>
            <span class="key-desc">最小化所有窗口</span>
          </li>
          <li>
            <span class="key-group"><kbd class="kbd">Esc</kbd></span>
            <span class="key-desc"
              >关闭应用启动器、剪贴板、通知面板，退出分享页的 MV 播放或列表多选模式</span
            >
          </li>
        </ul>

        <div class="subhead">编辑与搜索</div>
        <ul class="key-list">
          <li>
            <span class="key-group"><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">S</kbd></span>
            <span class="key-desc">在笔记、文件编辑器中保存当前内容</span>
          </li>
          <li>
            <span class="key-group"
              ><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">Enter</kbd></span
            >
            <span class="key-desc">在搜索框里强制用当前搜索引擎搜索（即使输入像网址）</span>
          </li>
        </ul>
      </section>

      <section class="card">
        <header class="card-head">
          <span class="card-icon"><IconMousePointer2 /></span>
          <div>
            <h2>桌面手势</h2>
            <p>
              在桌面壁纸空白处拖动或滑动至少 56px
              触发，支持触屏、触控笔和鼠标左键拖动；窗口、任务栏和按钮上不会触发。
            </p>
          </div>
        </header>
        <div class="gesture-grid">
          <div v-for="gesture in gestures" :key="gesture.key" class="gesture">
            <span class="gesture-arrow"><component :is="gesture.icon" /></span>
            <div class="gesture-text">
              <strong>{{ gesture.label }}</strong>
              <span>{{ gesture.desc }}</span>
            </div>
          </div>
        </div>
      </section>

      <section class="card">
        <header class="card-head">
          <span class="card-icon"><IconSmartphone /></span>
          <div>
            <h2>移动端窗口切换</h2>
            <p>
              窄屏下只要打开了窗口，屏幕边缘就会出现一个可拖动的悬浮小圆点，点一下就能管理最近任务。
            </p>
          </div>
        </header>
        <ul class="tip-list">
          <li>
            <span class="tip-icon"><IconLayers /></span>
            <span
              ><strong>点击悬浮圆点</strong>，弹出最近任务卡片，可以切换窗口、单独关闭窗口，或使用卡片底部的「回到桌面」「全部关闭」。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconMinimize2 /></span>
            <span
              ><strong>长按悬浮圆点</strong>，最小化所有窗口回到桌面，圆点会保留，随时可从最近任务里恢复窗口。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconMousePointer2 /></span>
            <span
              ><strong>拖动悬浮圆点</strong>，松手后自动吸附到最近的屏幕左 / 右边缘并记住位置；只打开一个窗口时也会显示。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconSparkles /></span>
            <span
              ><strong>切换窗口</strong>时新窗口会从下方轻滑入；点击最近任务卡片外的遮罩或按 Esc 可关闭卡片。</span
            >
          </li>
        </ul>
      </section>

      <section class="card">
        <header class="card-head">
          <span class="card-icon"><IconMusic2 /></span>
          <div>
            <h2>音乐快捷键与手势</h2>
            <p>不想切窗口也能控制播放；音乐窗口没打开时会自动帮你拉起。</p>
          </div>
        </header>

        <div class="subhead">任意界面（含媒体键）</div>
        <ul class="key-list">
          <li>
            <span class="key-group"
              ><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">Alt</kbd
              ><kbd class="kbd">Space</kbd></span
            >
            <span class="key-desc">播放 / 暂停</span>
          </li>
          <li>
            <span class="key-group"
              ><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">Alt</kbd><kbd class="kbd">←</kbd
              ><kbd class="kbd">→</kbd></span
            >
            <span class="key-desc">上一首 / 下一首</span>
          </li>
          <li>
            <span class="key-group"
              ><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">Alt</kbd><kbd class="kbd">↑</kbd
              ><kbd class="kbd">↓</kbd></span
            >
            <span class="key-desc">音量 +5% / −5%</span>
          </li>
          <li>
            <span class="key-group"><kbd class="kbd">媒体键</kbd></span>
            <span class="key-desc">键盘上的播放暂停、上一首、下一首和音量键同样有效</span>
          </li>
        </ul>

        <div class="subhead">音乐窗口内</div>
        <ul class="key-list">
          <li>
            <span class="key-group"><kbd class="kbd">Space</kbd></span>
            <span class="key-desc">播放 / 暂停</span>
          </li>
          <li>
            <span class="key-group"
              ><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">←</kbd><kbd class="kbd">→</kbd></span
            >
            <span class="key-desc">上一首 / 下一首</span>
          </li>
          <li>
            <span class="key-group"
              ><kbd class="kbd">Ctrl / ⌘</kbd><kbd class="kbd">↑</kbd><kbd class="kbd">↓</kbd></span
            >
            <span class="key-desc">音量 +5% / −5%</span>
          </li>
        </ul>

        <div class="subhead">播放器操作</div>
        <ul class="tip-list">
          <li>
            <span class="tip-icon"><IconMusic2 /></span>
            <span
              ><strong>点击底部播放栏任意位置</strong>（或聚焦后按 Enter）展开 /
              收起播放器；点击「正在播放」标题或右上角箭头也能收起。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconMousePointer2 /></span>
            <span
              ><strong>点击歌词任意一行</strong
              >跳转到对应进度；歌词区支持翻译开关、对齐方式、字体大小和全屏歌词，设置会保存在本地。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconKeyboard /></span>
            <span
              ><strong>拖动进度条和音量条</strong
              >调整播放进度与音量，点按滑条任意位置也可以直接定位。</span
            >
          </li>
          <li>
            <span class="tip-icon"><IconSparkles /></span>
            <span
              ><strong>点击封面</strong
              >查看歌曲属性；播放器「设备」标签里可以查看其他设备的播放状态并远程接管控制。</span
            >
          </li>
        </ul>
      </section>

      <footer class="welcome-foot">
        <p class="foot-tip">按 <kbd class="kbd">H</kbd> 或从启动器打开「欢迎」，随时回到这里。</p>
        <a
          class="foot-repo"
          href="https://github.com/zxecsm/haven"
          target="_blank"
          rel="noopener noreferrer"
        >
          <IconGithub />
          <span>GitHub</span>
        </a>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.welcome-app {
  height: 100%;
  overflow: auto;
  background: var(--h-surface);
  container-type: inline-size;
}

.welcome-inner {
  display: flex;
  flex-direction: column;
  gap: 1rem;
  width: 100%;
  max-width: 58rem;
  padding: 1.25rem 1.25rem 2rem;
  margin: 0 auto;
}

.hero {
  position: relative;
  display: flex;
  gap: 1.5rem;
  align-items: center;
  padding: 1.375rem 1.5rem 1.5rem;
  overflow: hidden;
  background:
    radial-gradient(
      circle at 100% 0%,
      color-mix(in oklab, var(--h-primary) 22%, transparent),
      transparent 58%
    ),
    var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius);
}

.hero-main {
  flex: 1;
  min-width: 0;
}

.hero-cat {
  width: 8.5rem;
  opacity: 0.92;
}

.hero-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  margin-bottom: 0.625rem;
  font-size: 1.125rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.625rem;
}

.hero-kicker {
  margin: 0 0 0.25rem;
  font-size: 0.75rem;
  letter-spacing: 0.08em;
  color: var(--h-text-dim);
}

.hero-title {
  margin: 0;
  font-size: 1.5rem;
  font-weight: 700;
  line-height: 1.3;
  color: var(--h-text-strong);
}

.hero-lead {
  max-width: 44rem;
  margin: 0.5rem 0 0;
  font-size: 0.8125rem;
  line-height: 1.65;
  color: var(--h-text);
}

.hero-tagline {
  margin: 0.4rem 0 0;
  font-size: 0.75rem;
  font-weight: 500;
  color: var(--h-primary);
}

.hero-badges {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  margin-top: 0.875rem;
}

.badge {
  display: inline-flex;
  gap: 0.3rem;
  align-items: center;
  padding: 0.25rem 0.55rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999px;
}

.badge svg {
  width: 0.8125rem;
  height: 0.8125rem;
  color: var(--h-primary);
}

.card {
  padding: 1rem 1.125rem 1.125rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius);
}

.card-head {
  display: flex;
  gap: 0.75rem;
  align-items: flex-start;
  margin-bottom: 0.875rem;
}

.card-icon {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  font-size: 0.9375rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.5rem;
}

.card-head h2 {
  margin: 0;
  font-size: 0.9375rem;
  font-weight: 600;
  line-height: 1.5;
  color: var(--h-text-strong);
}

.card-head p {
  margin: 0.125rem 0 0;
  font-size: 0.75rem;
  line-height: 1.55;
  color: var(--h-text-dim);
}

.subhead {
  margin: 0.875rem 0 0.5rem;
  font-size: 0.6875rem;
  font-weight: 600;
  letter-spacing: 0.05em;
  color: var(--h-text-dim);
}

.card-head + .subhead {
  margin-top: 0;
}

.feature-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(9.5rem, 1fr));
  gap: 0.5rem;
}

.feature {
  padding: 0.625rem 0.75rem;
  background: var(--h-surface-2);
  border-radius: 0.5rem;
}

.feature h3 {
  margin: 0;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.feature p {
  margin: 0.1875rem 0 0;
  font-size: 0.6875rem;
  line-height: 1.55;
  color: var(--h-text-dim);
}

.app-key-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(7.5rem, 1fr));
  gap: 0.375rem;
}

.app-key-item {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.4rem 0.55rem;
  background: var(--h-surface-2);
  border-radius: 0.5rem;
}

.app-key-glyph {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
}

.app-key-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.kbd {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  height: 1.375rem;
  min-width: 1.375rem;
  padding: 0 0.375rem;
  font-family: var(--h-font-mono);
  font-size: 0.625rem;
  font-weight: 600;
  line-height: 1;
  color: var(--h-text-strong);
  white-space: nowrap;
  background: var(--h-surface);
  border: 1px solid var(--h-border-strong);
  border-bottom-width: 2px;
  border-radius: 0.375rem;
}

.key-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding: 0;
  margin: 0;
  list-style: none;
}

.key-list li {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem 0.75rem;
  align-items: center;
  padding: 0.4rem 0.55rem;
  background: var(--h-surface-2);
  border-radius: 0.5rem;
}

.key-group {
  display: inline-flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
}

.key-desc {
  flex: 1;
  min-width: 10rem;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--h-text);
}

.gesture-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(10rem, 1fr));
  gap: 0.5rem;
}

.gesture {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  padding: 0.625rem 0.75rem;
  background:
    linear-gradient(
      135deg,
      color-mix(in oklab, var(--h-primary) 10%, transparent),
      transparent 70%
    ),
    var(--h-surface-2);
  border-radius: 0.5rem;
}

.gesture-arrow {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  font-size: 0.9375rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.5rem;
}

.gesture-text {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.gesture-text strong {
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.gesture-text span {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.tip-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding: 0;
  margin: 0;
  list-style: none;
}

.tip-list li {
  display: flex;
  gap: 0.55rem;
  align-items: flex-start;
  padding: 0.45rem 0.55rem;
  font-size: 0.75rem;
  line-height: 1.6;
  color: var(--h-text);
  background: var(--h-surface-2);
  border-radius: 0.5rem;
}

.tip-list strong {
  font-weight: 600;
  color: var(--h-text-strong);
}

.tip-icon {
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  margin-top: 0.0625rem;
  font-size: 0.75rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.375rem;
}

.welcome-foot {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  padding: 0.25rem 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.foot-tip {
  margin: 0;
}

.welcome-foot .kbd {
  margin: 0 0.125rem;
  vertical-align: middle;
}

.foot-repo {
  display: inline-flex;
  gap: 0.3rem;
  align-items: center;
  padding: 0.25rem 0.65rem;
  color: var(--h-text-dim);
  text-decoration: none;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999px;
  transition:
    color 0.18s ease,
    background-color 0.18s ease,
    border-color 0.18s ease;
}

.foot-repo:hover {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.foot-repo svg {
  width: 0.875rem;
  height: 0.875rem;
}

/* 根据欢迎窗口自身宽度适配，而不是整个视口 */
@container (max-width: 767px) {
  .welcome-inner {
    gap: 0.75rem;
    padding: 0.875rem 0.875rem 1.5rem;
  }

  .hero {
    display: block;
    padding: 1rem 1rem 1.125rem;
  }

  .hero-cat {
    position: absolute;
    top: 1rem;
    right: 1rem;
    width: 3.75rem;
  }

  .hero-title {
    font-size: 1.25rem;
  }

  .card {
    padding: 0.875rem 0.875rem 1rem;
  }
}
</style>
