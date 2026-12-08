interface SiteBootstrap {
  customHead?: string;
  customBody?: string;
}

function appendHtml(target: HTMLElement, html: string): void {
  if (!html.trim()) return;

  const template = document.createElement('template');
  template.innerHTML = html;
  const scripts: HTMLScriptElement[] = [];

  for (const node of Array.from(template.content.childNodes)) {
    if (node.nodeName === 'SCRIPT') {
      scripts.push(node as HTMLScriptElement);
      continue;
    }
    target.appendChild(node.cloneNode(true));
  }

  // innerHTML 插入的 script 不会执行，必须重新创建节点并挂到 DOM
  for (const old of scripts) {
    const script = document.createElement('script');
    for (const attribute of Array.from(old.attributes)) {
      script.setAttribute(attribute.name, attribute.value);
    }
    script.text = old.text;
    target.appendChild(script);
  }
}

/**
 * 开发环境（Vite）没有服务端 index 注入，这里从公开 bootstrap 读取
 * 管理员自定义的 head/body 代码并挂到当前页面。
 * 生产环境由 server/web/static.ts 注入，并通过 meta 标记避免重复执行。
 */
export async function injectCustomCode(): Promise<void> {
  if (document.querySelector('meta[name="haven-custom-code"]')) return;

  try {
    const response = await fetch('/api/auth/bootstrap', { credentials: 'include' });
    if (!response.ok) return;
    const data = (await response.json()) as SiteBootstrap;
    const head = data.customHead?.trim() ?? '';
    const body = data.customBody?.trim() ?? '';
    if (!head && !body) return;

    const marker = document.createElement('meta');
    marker.name = 'haven-custom-code';
    marker.content = '1';
    document.head.appendChild(marker);

    appendHtml(document.head, head);
    appendHtml(document.body, body);
  } catch {
    // 自定义代码失败不影响应用启动
  }
}
