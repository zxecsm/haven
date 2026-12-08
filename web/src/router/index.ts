import { createRouter, createWebHistory } from 'vue-router';

import { useAuthStore } from '@/stores/auth';

declare module 'vue-router' {
  interface RouteMeta {
    public?: boolean;
    title?: string;
  }
}

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('@/pages/LoginPage.vue'),
      meta: { public: true, title: '登录' },
    },
    {
      path: '/',
      name: 'home',
      component: () => import('@/pages/HomePage.vue'),
      meta: { title: '桌面' },
    },
    {
      path: '/s/:token',
      name: 'share',
      component: () => import('@/pages/SharePage.vue'),
      meta: { public: true, title: '分享' },
    },
    {
      path: '/addbmk',
      name: 'add-bookmark',
      component: () => import('@/pages/AddBookmarkPage.vue'),
      meta: { title: '保存书签' },
    },
    {
      path: '/ui',
      name: 'ui-kit',
      component: () => import('@/pages/UiKitPage.vue'),
      meta: { title: 'UI 组件' },
    },
    {
      path: '/:pathMatch(.*)*',
      name: 'not-found',
      component: () => import('@/pages/NotFoundPage.vue'),
      meta: { public: true, title: '页面不存在' },
    },
  ],
});

router.beforeEach(async (to) => {
  const auth = useAuthStore();

  if (!auth.ready) await auth.fetchUser();

  if (to.meta.public) {
    if (to.name === 'login' && auth.user) return { name: 'home' };
    return true;
  }

  if (!auth.user) {
    return { name: 'login', query: { redirect: to.fullPath } };
  }

  return true;
});

router.afterEach((to) => {
  document.title = to.meta.title ? `${to.meta.title} · Haven` : 'Haven';
});
