import DOMPurify from 'dompurify';
import MarkdownIt, { type Token } from 'markdown-it';
import markdownItAbbr from 'markdown-it-abbr';
import markdownItContainer from 'markdown-it-container';
import markdownItDeflist from 'markdown-it-deflist';
import { full as markdownItEmoji } from 'markdown-it-emoji';
import markdownItFootnote from 'markdown-it-footnote';
import markdownItIns from 'markdown-it-ins';
import markdownItMark from 'markdown-it-mark';
import markdownItSub from 'markdown-it-sub';
import markdownItSup from 'markdown-it-sup';
import markdownItTaskLists from 'markdown-it-task-lists';

const md = new MarkdownIt({ html: true, linkify: true, breaks: false });

md.use(markdownItMark);
md.use(markdownItTaskLists, { enabled: false, label: true });
md.use(markdownItIns);
md.use(markdownItSub);
md.use(markdownItSup);
md.use(markdownItEmoji);
md.use(markdownItFootnote);
md.use(markdownItDeflist);
md.use(markdownItAbbr);

const containers: Record<string, string> = {
  tip: '提示',
  info: '说明',
  note: '笔记',
  warning: '注意',
  danger: '警告',
};

for (const [type, label] of Object.entries(containers)) {
  md.use(markdownItContainer, type, {
    render(tokens: Token[], idx: number) {
      const token = tokens[idx];
      if (!token) return '';
      if (token.nesting === 1) {
        const title = token.info.trim().slice(type.length).trim() || label;
        return `<div class="md-container md-container-${type}"><p class="md-container-title">${md.utils.escapeHtml(
          title,
        )}</p>\n`;
      }
      return '</div>\n';
    },
  });
}

md.renderer.rules.link_open = (tokens, idx, options) => {
  const token = tokens[idx];
  if (token) {
    const href = String(token.attrGet('href') ?? '');
    if (href && !href.startsWith('#')) {
      token.attrSet('target', '_blank');
      token.attrSet('rel', 'noopener noreferrer');
    }
  }
  return md.renderer.renderToken(tokens, idx, options);
};

/** 图床地址 /i/<id> 的预览改用缩略图，点击再打开原图 */
const LOCAL_IMAGE_PATH = /(?:^|\/)i\/([0-9A-Za-z]{20,32})(?:[?#].*)?$/;

function localImageThumb(src: string): string {
  const match = LOCAL_IMAGE_PATH.exec(src);
  return match ? `/i/${match[1]}/thumb` : '';
}

/** 给任意 MarkdownIt 实例安装笔记图片规则：本地图缩略显示，外部图标记为外链 */
export function configureMarkdownImages(markdown: InstanceType<typeof MarkdownIt>): void {
  const defaultRenderer = markdown.renderer.rules.image;
  markdown.renderer.rules.image = (tokens, idx, options, env, self) => {
    const token = tokens[idx];
    if (!token) {
      return defaultRenderer
        ? defaultRenderer(tokens, idx, options, env, self)
        : self.renderToken(tokens, idx, options);
    }

    const src = String(token.attrGet('src') ?? '');
    const thumb = localImageThumb(src);
    token.attrSet('loading', 'lazy');
    token.attrSet('decoding', 'async');
    token.attrSet('tabindex', '0');
    if (thumb) {
      token.attrSet('src', thumb);
      token.attrSet('data-original', src);
    } else {
      token.attrSet('data-external', '1');
    }

    return defaultRenderer
      ? defaultRenderer(tokens, idx, options, env, self)
      : self.renderToken(tokens, idx, options);
  };
}

configureMarkdownImages(md);

/** 把 token 的源码行号写进属性，渲染出的元素就能带 data-line 锚点 */
export function addTokenLines(tokens: Token[]): void {
  for (const token of tokens) {
    if (!token.map) continue;
    token.attrSet('data-line', String(token.map[0] + 1));
    // inline 子 token 没有自己的 map，继承父级行号，行内渲染器可据此补锚点
    if (token.type === 'inline' && token.children) {
      for (const child of token.children) {
        if (!child.map) child.map = token.map;
      }
    }
  }
}

const VOID_TAGS = new Set([
  'area',
  'base',
  'br',
  'col',
  'embed',
  'hr',
  'img',
  'input',
  'link',
  'meta',
  'param',
  'source',
  'track',
  'wbr',
]);

const CODE_TAG = /<(\/?)([A-Za-z][\w-]*)([^>]*?)(\/?)>/g;

/**
 * 把语法高亮后的代码拆成逐行 span，每行带源码行号。
 * 跨行的 hljs 标签会在行尾闭合、下一行开头重开，视觉结果不变。
 */
export function wrapCodeLines(html: string, firstLine: number): string {
  const rawLines = html.split('\n');
  const endedWithNewline = rawLines.length > 0 && rawLines[rawLines.length - 1] === '';
  if (endedWithNewline) rawLines.pop();

  const stack: Array<{ name: string; open: string }> = [];
  const output: string[] = [];

  rawLines.forEach((rawLine, index) => {
    const reopen = stack.map((item) => item.open).join('');
    let content = '';
    let cursor = 0;
    CODE_TAG.lastIndex = 0;

    let match: RegExpExecArray | null;
    while ((match = CODE_TAG.exec(rawLine)) !== null) {
      const tag = match[0];
      const closing = match[1];
      const name = match[2] ?? '';
      const selfClosing = match[4];
      content += rawLine.slice(cursor, match.index);
      cursor = match.index + tag.length;
      const lower = name.toLowerCase();

      if (closing === '/') {
        for (let i = stack.length - 1; i >= 0; i -= 1) {
          if (stack[i]!.name === lower) {
            stack.splice(i, 1);
            break;
          }
        }
      } else if (selfClosing !== '/' && !VOID_TAGS.has(lower)) {
        stack.push({ name: lower, open: tag });
      }
      content += tag;
    }
    content += rawLine.slice(cursor);

    if (content === '') {
      output.push('');
      return;
    }

    const close = stack
      .slice()
      .reverse()
      .map((item) => `</${item.name}>`)
      .join('');
    output.push(
      `${reopen}<span class="md-code-line" data-line="${firstLine + index}">${content}${close}</span>`,
    );
  });

  return output.join('\n') + (endedWithNewline ? '\n' : '');
}

DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  if (node.tagName === 'A') {
    node.setAttribute('rel', 'noopener noreferrer');
  }
  if (node.tagName === 'INPUT') {
    // 只保留任务列表的只读复选框，其余表单控件/输入框一律移除
    const type = (node.getAttribute('type') ?? '').toLowerCase();
    if (type !== 'checkbox' || !node.hasAttribute('disabled')) {
      node.remove();
      return;
    }
    for (const attr of Array.from(node.attributes)) {
      if (!['type', 'disabled', 'checked', 'class'].includes(attr.name)) {
        node.removeAttribute(attr.name);
      }
    }
    node.setAttribute('type', 'checkbox');
    node.setAttribute('disabled', '');
  }
  if (node.tagName === 'IMG') {
    const src = node.getAttribute('src') ?? '';
    const thumb = localImageThumb(src);
    if (thumb) {
      node.setAttribute('src', thumb);
      node.setAttribute('data-original', src);
    } else if (!node.hasAttribute('data-original')) {
      node.setAttribute('data-external', '1');
    }
    node.setAttribute('loading', 'lazy');
    node.setAttribute('decoding', 'async');
    node.setAttribute('tabindex', '0');
  }
});

/** 笔记渲染统一净化入口：编辑器预览和公开页共用 */
export function sanitizeNoteHtml(html: string): string {
  return DOMPurify.sanitize(html, {
    ADD_ATTR: [
      'target',
      'rel',
      'loading',
      'decoding',
      'tabindex',
      'data-original',
      'data-external',
      'data-line',
      'type',
      'disabled',
      'checked',
    ],
    FORBID_TAGS: ['style', 'form', 'button', 'textarea', 'select', 'option'],
    FORBID_ATTR: ['style'],
  });
}

/** 公开页渲染笔记：允许 Markdown 里的 HTML，但必须经过 DOMPurify 净化 */
export function renderNoteMarkdown(source: string): string {
  return sanitizeNoteHtml(md.render(source));
}
