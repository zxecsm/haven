import { css } from '@codemirror/lang-css';
import { html } from '@codemirror/lang-html';
import { javascript } from '@codemirror/lang-javascript';
import { json } from '@codemirror/lang-json';
import { markdown } from '@codemirror/lang-markdown';
import { python } from '@codemirror/lang-python';
import { sql } from '@codemirror/lang-sql';
import { xml } from '@codemirror/lang-xml';
import { yaml } from '@codemirror/lang-yaml';
import { StreamLanguage } from '@codemirror/language';
import { c, cpp, csharp, java, kotlin } from '@codemirror/legacy-modes/mode/clike';
import { dockerFile } from '@codemirror/legacy-modes/mode/dockerfile';
import { go } from '@codemirror/legacy-modes/mode/go';
import { lua } from '@codemirror/legacy-modes/mode/lua';
import { powerShell } from '@codemirror/legacy-modes/mode/powershell';
import { properties } from '@codemirror/legacy-modes/mode/properties';
import { ruby } from '@codemirror/legacy-modes/mode/ruby';
import { rust } from '@codemirror/legacy-modes/mode/rust';
import { shell } from '@codemirror/legacy-modes/mode/shell';
import { toml } from '@codemirror/legacy-modes/mode/toml';
import type { Extension } from '@codemirror/state';

/** 文件编辑器的语法高亮：后缀不认识时退回纯文本 */
export function editorLanguage(ext: string): Extension {
  switch (ext.toLowerCase()) {
    case 'js':
    case 'mjs':
    case 'cjs':
    case 'jsx':
      return javascript({ jsx: true });
    case 'ts':
    case 'tsx':
      return javascript({ typescript: true, jsx: ext === 'tsx' });
    case 'json':
    case 'jsonc':
      return json();
    case 'md':
    case 'markdown':
      return markdown();
    case 'html':
    case 'htm':
    case 'vue':
    case 'svelte':
      return html();
    case 'css':
    case 'scss':
    case 'less':
      return css();
    case 'py':
      return python();
    case 'sql':
      return sql();
    case 'xml':
    case 'svg':
      return xml();
    case 'yaml':
    case 'yml':
      return yaml();
    case 'sh':
    case 'bash':
    case 'zsh':
      return StreamLanguage.define(shell);
    case 'ps1':
      return StreamLanguage.define(powerShell);
    case 'go':
      return StreamLanguage.define(go);
    case 'rs':
      return StreamLanguage.define(rust);
    case 'lua':
      return StreamLanguage.define(lua);
    case 'rb':
      return StreamLanguage.define(ruby);
    case 'toml':
      return StreamLanguage.define(toml);
    case 'ini':
    case 'conf':
    case 'env':
    case 'properties':
      return StreamLanguage.define(properties);
    case 'dockerfile':
      return StreamLanguage.define(dockerFile);
    case 'java':
      return StreamLanguage.define(java);
    case 'kt':
      return StreamLanguage.define(kotlin);
    case 'c':
    case 'h':
      return StreamLanguage.define(c);
    case 'cpp':
    case 'hpp':
      return StreamLanguage.define(cpp);
    case 'cs':
      return StreamLanguage.define(csharp);
    default:
      return [];
  }
}
