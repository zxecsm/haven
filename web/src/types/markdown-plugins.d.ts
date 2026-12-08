declare module 'markdown-it-mark' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-ins' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-sub' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-sup' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-footnote' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-deflist' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-abbr' {
  import type { PluginSimple } from 'markdown-it';

  const plugin: PluginSimple;
  export default plugin;
}

declare module 'markdown-it-emoji' {
  import type { PluginSimple } from 'markdown-it';

  export const full: PluginSimple;
  export const light: PluginSimple;
  export const bare: PluginSimple;
}

declare module 'markdown-it-task-lists' {
  import type { PluginWithOptions } from 'markdown-it';

  interface TaskListOptions {
    enabled?: boolean;
    label?: boolean;
    labelAfter?: boolean;
  }

  const plugin: PluginWithOptions<TaskListOptions>;
  export default plugin;
}

declare module 'markdown-it-container' {
  import type { PluginWithOptions, Renderer, Token } from 'markdown-it';

  interface ContainerOptions {
    validate?: (params: string) => boolean;
    render?: (
      tokens: Token[],
      idx: number,
      options: unknown,
      env: unknown,
      self: Renderer,
    ) => string;
  }

  const plugin: PluginWithOptions<ContainerOptions>;
  export default plugin;
}
