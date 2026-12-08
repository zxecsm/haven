import type { AccentName } from '@/stores/settings';

/**
 * Naive UI 的部分组件（Tag、Message 等）会对颜色做运算，
 * 必须传具体颜色值，不能传 var(--h-primary)。
 * 所以这里维护一份与 tokens.css 对应的色板，供 Naive themeOverrides 使用。
 */

interface Rgb {
  r: number;
  g: number;
  b: number;
}

function parseHex(hex: string): Rgb {
  const value = hex.replace('#', '');
  const full =
    value.length === 3
      ? value
          .split('')
          .map((char) => char + char)
          .join('')
      : value;

  return {
    r: Number.parseInt(full.slice(0, 2), 16),
    g: Number.parseInt(full.slice(2, 4), 16),
    b: Number.parseInt(full.slice(4, 6), 16),
  };
}

function toHex({ r, g, b }: Rgb): string {
  const part = (value: number) => Math.round(value).toString(16).padStart(2, '0');
  return `#${part(r)}${part(g)}${part(b)}`;
}

/** 把 base 向 target 混合 amount（0-1），用于推导 hover/pressed */
export function mixColor(base: string, target: string, amount: number): string {
  const from = parseHex(base);
  const to = parseHex(target);
  return toHex({
    r: from.r + (to.r - from.r) * amount,
    g: from.g + (to.g - from.g) * amount,
    b: from.b + (to.b - from.b) * amount,
  });
}

export const ACCENT_BASE: Record<AccentName, string> = {
  cyan: '#22d3ee',
  indigo: '#6366f1',
  emerald: '#34d399',
  amber: '#fbbf24',
  rose: '#fb7185',
};

const NEUTRAL = {
  dark: {
    text: '#e2e8f0',
    textStrong: '#f8fafc',
    textDim: '#94a3b8',
    border: 'rgba(148, 163, 184, 0.18)',
    surface: '#0a101c',
    surface2: 'rgba(148, 163, 184, 0.07)',
    hover: 'rgba(148, 163, 184, 0.16)',
    pressed: 'rgba(148, 163, 184, 0.26)',
    success: '#34d399',
    warning: '#fbbf24',
    danger: '#f87171',
    info: '#6366f1',
  },
  light: {
    text: '#1e293b',
    textStrong: '#0f172a',
    textDim: '#64748b',
    border: 'rgba(15, 23, 42, 0.10)',
    surface: '#ffffff',
    surface2: 'rgba(15, 23, 42, 0.04)',
    hover: 'rgba(15, 23, 42, 0.06)',
    pressed: 'rgba(15, 23, 42, 0.12)',
    success: '#059669',
    warning: '#d97706',
    danger: '#dc2626',
    info: '#4f46e5',
  },
} as const;

export interface Palette {
  primary: string;
  primaryHover: string;
  primaryPressed: string;
  primarySuppl: string;
  text: string;
  textStrong: string;
  textDim: string;
  border: string;
  surface: string;
  surface2: string;
  hover: string;
  pressed: string;
  success: string;
  warning: string;
  danger: string;
  info: string;
}

export function buildPalette(accent: AccentName, isDark: boolean): Palette {
  const base = ACCENT_BASE[accent];
  const neutral = NEUTRAL[isDark ? 'dark' : 'light'];

  // 浅色主题下把强调色压深，保证白底上的可读性
  const primary = isDark ? base : mixColor(base, '#0f172a', 0.3);

  return {
    primary,
    primaryHover: isDark ? mixColor(base, '#ffffff', 0.18) : mixColor(base, '#0f172a', 0.2),
    primaryPressed: isDark ? mixColor(base, '#000000', 0.18) : mixColor(base, '#0f172a', 0.42),
    primarySuppl: primary,
    ...neutral,
  };
}
