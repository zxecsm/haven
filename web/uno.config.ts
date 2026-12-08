import {
  defineConfig,
  presetWind3,
  transformerDirectives,
  transformerVariantGroup,
} from 'unocss';

export default defineConfig({
  // 图标改用 unplugin-icons（inline SVG 组件），这里只保留原子类
  presets: [presetWind3()],
  transformers: [transformerDirectives(), transformerVariantGroup()],
  theme: {
    colors: {
      primary: 'var(--h-primary)',
      panel: 'var(--h-panel)',
      line: 'var(--h-border)',
      dim: 'var(--h-text-dim)',
    },
  },
  shortcuts: {
    'flex-center': 'flex items-center justify-center',
    'glass-panel': 'bg-[var(--h-panel)] border border-[var(--h-border)] backdrop-blur-xl',
    'icon-btn':
      'flex-center h-8 w-8 cursor-pointer rounded-lg text-dim transition hover:(bg-white/10 text-white)',
  },
});
