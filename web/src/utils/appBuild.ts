/**
 * 当前页面加载的前端构建 ID。
 * 生产环境由服务端在 index.html 的 <head> 里注入；Vite 开发服务器没有这个 meta，
 * 此时返回空串，前端不做版本对比（开发模式交给 HMR）。
 */
export const clientBuildId: string = (() => {
  const meta = document.querySelector<HTMLMetaElement>('meta[name="haven-build"]');
  return meta?.content.trim() ?? '';
})();
