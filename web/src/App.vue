<script setup lang="ts">
import {
  darkTheme,
  dateZhCN,
  NConfigProvider,
  NDialogProvider,
  NMessageProvider,
  zhCN,
} from 'naive-ui';
import type { GlobalThemeOverrides } from 'naive-ui';
import { computed, onMounted } from 'vue';
import { useRoute } from 'vue-router';

import AppearanceControl from '@/components/AppearanceControl.vue';
import AppUpdateDialog from '@/components/AppUpdateDialog.vue';
import CatWalkLoader from '@/components/CatWalkLoader.vue';
import ClickHearts from '@/components/ClickHearts.vue';
import TrackHud from '@/components/TrackHud.vue';
import VolumeHud from '@/components/VolumeHud.vue';
import { installTouchDrag } from '@/composables/useTouchDrag';
import { useSettingsStore } from '@/stores/settings';
import { buildPalette } from '@/theme/palette';

const settings = useSettingsStore();
const route = useRoute();

onMounted(installTouchDrag);
/** 登录 / 分享 / 404 等路由页只保留通用外观设置，桌面专属项在任务栏里 */
const showRouteAppearance = computed(() => Boolean(route.name) && route.name !== 'home');

const naiveTheme = computed(() => (settings.isDark ? darkTheme : null));
const palette = computed(() => buildPalette(settings.accent, settings.isDark));

/**
 * Naive UI 的尺寸全部换成 rem，跟随全局缩放；
 * 颜色用具体色值（Tag/Message 会做颜色运算，不能传 CSS 变量）。
 */
const themeOverrides = computed<GlobalThemeOverrides>(() => {
  const p = palette.value;

  return {
    common: {
      primaryColor: p.primary,
      primaryColorHover: p.primaryHover,
      primaryColorPressed: p.primaryPressed,
      primaryColorSuppl: p.primarySuppl,
      infoColor: p.info,
      successColor: p.success,
      warningColor: p.warning,
      errorColor: p.danger,

      fontFamily: 'var(--h-font)',
      fontSize: '0.9375rem',
      fontSizeMini: '0.75rem',
      fontSizeTiny: '0.75rem',
      fontSizeSmall: '0.8125rem',
      fontSizeMedium: '0.875rem',
      fontSizeLarge: '0.9375rem',
      fontSizeHuge: '1rem',

      heightMini: '1.25rem',
      heightTiny: '1.5rem',
      heightSmall: '1.75rem',
      heightMedium: '2.125rem',
      heightLarge: '2.5rem',
      heightHuge: '2.75rem',

      borderRadius: '0.625rem',
      borderRadiusSmall: '0.4375rem',

      bodyColor: p.surface,
      cardColor: p.surface,
      modalColor: p.surface,
      popoverColor: p.surface,
      inputColor: p.surface2,

      textColorBase: p.text,
      textColor1: p.textStrong,
      textColor2: p.text,
      textColor3: p.textDim,

      borderColor: p.border,
      dividerColor: p.border,
      hoverColor: p.hover,
      pressedColor: p.pressed,
    },
    Button: {
      heightTiny: '1.5rem',
      heightSmall: '1.75rem',
      heightMedium: '2.125rem',
      heightLarge: '2.5rem',
      fontSizeTiny: '0.75rem',
      fontSizeSmall: '0.8125rem',
      fontSizeMedium: '0.875rem',
      fontSizeLarge: '0.9375rem',
      paddingTiny: '0 0.5rem',
      paddingSmall: '0 0.75rem',
      paddingMedium: '0 1rem',
      paddingLarge: '0 1.25rem',
      borderRadiusTiny: '0.375rem',
      borderRadiusSmall: '0.5rem',
      borderRadiusMedium: '0.625rem',
      borderRadiusLarge: '0.75rem',
      iconSizeTiny: '0.75rem',
      iconSizeSmall: '0.875rem',
      iconSizeMedium: '1rem',
      iconSizeLarge: '1.125rem',
    },
    Input: {
      heightTiny: '1.5rem',
      heightSmall: '1.75rem',
      heightMedium: '2.125rem',
      heightLarge: '2.5rem',
      fontSizeTiny: '0.75rem',
      fontSizeSmall: '0.8125rem',
      fontSizeMedium: '0.875rem',
      fontSizeLarge: '0.9375rem',
      borderRadius: '0.625rem',
      paddingMedium: '0 0.75rem',
      paddingLarge: '0 0.875rem',
    },
    Form: {
      labelFontSizeTopSmall: '0.75rem',
      labelFontSizeTopMedium: '0.8125rem',
      labelTextColor: p.textDim,
      feedbackFontSizeSmall: '0.6875rem',
      feedbackFontSizeMedium: '0.75rem',
      feedbackTextColor: p.textDim,
    },
    FormItem: {
      labelFontSizeTopSmall: '0.75rem',
      labelFontSizeTopMedium: '0.8125rem',
      labelTextColor: p.textDim,
      feedbackFontSizeSmall: '0.6875rem',
      feedbackFontSizeMedium: '0.75rem',
      feedbackTextColor: p.textDim,
    },
  };
});
</script>

<template>
  <NConfigProvider
    :theme="naiveTheme"
    :theme-overrides="themeOverrides"
    :locale="zhCN"
    :date-locale="dateZhCN"
  >
    <NMessageProvider
      :container-style="{ top: 'calc(var(--h-taskbar) + 0.75rem)' }"
      keep-alive-on-hover
    >
      <NDialogProvider>
        <Suspense>
          <RouterView />
          <template #fallback>
            <CatWalkLoader fullscreen label="页面加载中…" />
          </template>
        </Suspense>
        <ClickHearts />
        <VolumeHud />
        <TrackHud />
        <AppUpdateDialog />
        <AppearanceControl
          v-if="showRouteAppearance"
          :show-desktop-options="false"
          class="route-appearance"
          :class="{ 'route-appearance--above-modal': route.name === 'add-bookmark' }"
        />
      </NDialogProvider>
    </NMessageProvider>
  </NConfigProvider>
</template>

<style scoped>
.route-appearance {
  position: fixed;
  top: 1.25rem;
  right: 1.25rem;
  z-index: 20;
}

/* 快速添加页会弹出表单对话框，设置入口需要浮在遮罩之上 */
.route-appearance--above-modal {
  z-index: 3000;
}

@media (max-width: 767px) {
  .route-appearance {
    top: 1rem;
    right: 1rem;
  }
}
</style>
