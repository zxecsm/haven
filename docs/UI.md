# Haven UI 约定

窗口内容区域统一使用 Naive UI。桌面外壳、终端、代码编辑器、图片查看器等特殊界面保留自定义实现。

## 组件

### FormDialog

统一弹窗：`preset="card"`、无边框、固定宽度档位。

```vue
<FormDialog v-model:show="open" title="编辑" width="sm" @mask-click="confirmClose">
  <NForm label-placement="top" size="small">
    <FormField label="名称" required>
      <NInput v-model:value="name" />
    </FormField>
  </NForm>
  <template #footer>
    <FormActions :loading="saving" @cancel="close" @submit="save" />
  </template>
</FormDialog>
```

- `width`: `sm` = 24rem，`md` = 34rem，`lg` = 44rem
- 默认点击遮罩和 Esc 不关闭；需要时加 `mask-closable` / `close-on-esc`
- 有未保存内容时配合 `useDirtyForm`，把 `confirmMaskClose` / `closeNow` 绑到弹窗事件
  - `snapshot` 只返回用户可编辑的内容，不要把 `open` / `mode` 这类开关状态放进去
  - 移动端一次点按会触发 `touchend` 和补发的 `mouseup` 两次遮罩事件，`FormDialog`
    与 `useDirtyForm` 已内部去重；关闭弹窗统一调用 `closeNow()`，不要先手动改表单状态

### CaptchaDialog

可复用的点选文字验证弹窗（独立窗口，不嵌入业务表单布局）。登录被账号风控拦截（`AUTH_CAPTCHA_REQUIRED`）、注册与免密登录始终要求验证码，或分享密码输错达到阈值（`SHARE_CAPTCHA_REQUIRED`）时打开，用户在弹窗内按缩略图顺序点选文字后提交，父组件完成验证重试。

```vue
<CaptchaDialog
  v-model:show="captchaOpen"
  :submit-text="captchaSubmitText"
  :loading="captchaSubmitting"
  :error="captchaError"
  :reload-key="captchaReloadKey"
  @submit="onCaptchaSubmit"
  @clear-error="captchaError = ''"
/>
```

- 默认从 `GET /api/auth/captcha` 拉取验证码，并按设置里的当前明暗主题传 `theme=light|dark`；弹窗打开期间切换主题会自动换一张匹配配色的验证码；其它场景可通过 `loader` 传入自己的获取函数
- 弹窗内的提示区、主图占位与边框使用主题 CSS 变量（`--h-surface-2`、`--h-border`、`--h-text-*` 等），图片由服务端按主题绘制，整体随深浅模式切换
- `submit` 事件返回 `{ captchaId, captchaPoints }`；登录/注册/免密返回 `AUTH_CAPTCHA_INVALID` 或分享解锁返回 `SHARE_CAPTCHA_INVALID` 时，由父组件设置 `error` 并递增 `reloadKey` 刷新一张
- 弹窗标题固定为「安全验证」，只显示缩略图、点选区与操作按钮，不显示场景说明提示文案
- 登录页用同一弹窗按 `captchaScene` 区分登录、注册与免密登录的提交按钮文案；分享页在解锁表单提交被 `SHARE_CAPTCHA_REQUIRED` 拦截后打开同一弹窗
- 内置「重选」「换一张」、加载/失败占位和点击顺序编号；底部有「取消 / 验证」，按约定不显示右上角关闭按钮
- 提交中通过 `loading` 禁止关闭弹窗与重复点击

### 弹窗关闭按钮

macOS 的红绿灯只属于桌面窗口标题栏（`WindowFrame.vue`）：只有桌面窗口能拖动、
最小化、最大化，分享页的视频播放窗也用右上角 ×。所以「窗口风格」设置只影响
桌面窗口，不影响任何弹窗。

弹窗、浮层、任务栏面板在两种窗口风格下都用同一套右上角关闭按钮：
1.875rem × 1.625rem、0.375rem 圆角，悬停变白字红底。

**底部已经有「取消 / 关闭」的弹窗不要再放 ×**，退出动作由底部按钮承担：

- `FormDialog` 按 `$slots.footer` 自动处理，传了 `footer` 就不显示 ×
- `AppUpdateDialog` / `PwaInstallPrompt` 显式 `:closable="false"`
- `NDialog` 由 `useSafeDialog` 统一关掉 `closable`

没有 footer 的弹窗（属性、好友信息这类）和任务栏面板（通知中心、剪贴板、好友）
保留 ×，给关闭按钮加 `close` 类并复用 `styles/overlays.css` 里
「弹窗 / 面板关闭按钮」一段的约定。

窗口风格只在桌面任务栏的外观面板里提供（`showDesktopOptions`）；登录 / 分享等独立
路由没有桌面窗口，不显示这个选项。

### FormField

基于 `NFormItem`，统一 label、必填、提示和错误：

```vue
<FormField label="访问密码" hint="留空表示不需要密码">...</FormField>
```

### Select

统一的自定义下拉选择组件（替代 Naive UI 的 `NSelect`），基于 `NPopover` + `NVirtualList` + `SearchInput`，支持搜索、键盘操作、长列表和清除：

```vue
<Select v-model:value="type" :options="typeOptions" />
<Select v-model:value="playlistId" :options="playlistOptions" clearable placeholder="不加入歌单" />
```

- 沿用 `NSelect` 的常用属性命名：`v-model:value`、`options`、`size`、`placeholder`、`clearable`、`disabled`
- 选项格式为 `{ label, value, disabled? }`，值支持字符串、数字和 `null`
- `searchable` 默认 `auto`：选项多于 5 条时显示搜索框；可传 `true` / `false` 强制切换
- 默认 `search-mode="instant"` 输入即过滤；需要点按钮 / 回车才应用关键词时传 `submit`
- 弹层宽度随触发器与选项内容自适应，并限制在视口内；长列表使用虚拟滚动
- 支持上下键、Home / End、回车、Esc，Esc 只关闭下拉不会误关外层弹窗
- 弹层由 `NPopover` 挂到 body，自动复用任务栏高度和层级规则；不要再给组件外面套 `NSelect` 的样式覆盖

`FolderSelect` 基于 `Select` 封装：保留目录树拍平、路径展示、远程搜索和显式提交关键词，外观、搜索框、键盘操作统一由 `Select` 提供。

### FormActions

统一「取消 / 保存」的右侧布局和 loading / danger 状态：

```vue
<FormActions submit-text="创建" :loading="busy" danger @cancel="close" @submit="save" />
```

左侧需要额外操作（例如「测试连接」）时使用 `#extra` 插槽。

### SearchInput

自定义搜索框：输入框前面不显示搜索图标，清空按钮和搜索图标统一放在输入框尾部。

```vue
<SearchInput v-model="query" placeholder="搜索…" :busy="loading" @search="runSearch" />
```

- 输入框前面不再显示搜索图标
- 需要显式提交时，右侧显示可点击的搜索图标按钮
- 边输入边搜索时传 `debounce`，右侧搜索图标会自动隐藏
- 纯本地过滤传 `:show-button="false"`
- `#prefix`：前置选择器等自定义内容
- `#suffix`：输入框内部尾部操作
- `#actions`：输入框外部、搜索按钮前面的附加控件
- `size`：`tiny` / `small` / `medium` / `large`
- `variant="flat"`：去掉输入框自身背景和边框，用于浮动查找栏
- `submit-title`：右侧按钮的 title / aria-label，输入框兼作地址栏时传「打开」
- 下拉列表里的搜索框也复用 `SearchInput`：`Select` 默认 `search-mode="instant"` 时隐藏搜索按钮、边输入边过滤；`FolderSelect` 和 `search-mode="submit"` 保留搜索按钮，只在点击按钮、回车或清空时才应用关键词 / 触发远程搜索

### SelectionBar

批量操作栏：数量、全选图标、操作插槽、清除按钮。全选与列表勾选框使用同一套勾选样式，全部选中时显示选中态，点击切换全选 / 取消全选（图标带对应 `title` 与 `aria-label`）。批量按钮统一使用 `NButton size="tiny"`。

- 桌面端与手机端统一位于所属窗口底部，通过 Teleport 挂到 `.frame-body` 末尾的 `.selection-bar-layer`，作为文档流底部栏占位：顶部用一条分隔线与内容区隔开，宽度最大 100% 并居中，与窗口边框保留间距，背景与窗口内容区一致；操作项平铺居中，只有整行放不下时才换行；操作栏出现时内容区自动让出高度，不会遮住列表最后一项，无操作栏时收起不占空间
- 弹窗、内嵌面板、组件预览等不在窗口主体内的场景传 `inline`，按普通文档流渲染
- 清除按钮固定在操作区末尾，不占用额外宽度
- 触摸端通过勾选框或顶部「多选」按钮进入多选后，长按列表项做 Shift 区间选择，单击切换选中状态。无拖拽冲突的列表挂 `data-long-press-always`（聊天侧栏会话、群聊邀请成员候选列表、笔记回收站、待办、文件回收站、文件收藏/最近、回收站弹窗、图床、壁纸与壁纸历史、分享、SSH 文件管理、登录设备、管理员用户），未进入多选时长按会选中该项、设为锚点并进入多选，之后长按做区间选择。可拖拽的行由 `useTouchDrag` 派发同名长按事件：未进入多选时长按到点直接开始拖拽，不接管为多选（文件浏览、笔记树、书签分组/卡片、音乐歌单/歌曲、SSH 主机树与快捷命令只通过按钮或勾选进入多选）；已进入多选且存在选中项时长按派发区间选择，继续移动才转为拖拽（上述禁止拖拽的列表改由 `v-long-press` 处理区间选择，不触发拖拽）。聊天消息列表保留系统长按用于选择文本，通过菜单进入多选；未标记 `data-long-press-always` 且不可拖拽的列表，未进入多选时也不接管长按
- 可拖拽列表（笔记树、书签分组 / 卡片、音乐歌单 / 歌曲、SSH 主机树与快捷命令）进入多选状态后禁止拖拽调整顺序：`:draggable` 绑定需排除多选状态（重命名时同样禁止），`dragstart` 与拖放处理器中也要检查并提前返回；进入多选时同步清理拖拽状态，退出多选后恢复拖拽
- `v-long-press` 的绑定值必须是函数或箭头函数（如 `v-long-press="() => select(item)"`），不能写成立即调用形式 `v-long-press="select(item)"`，否则会在每次渲染时直接执行
- 批量栏里的选择下拉框统一使用 `Select` 或基于它的 `FolderSelect`（虚拟滚动 + 搜索 + 路径展示），弹层宽度按选项内容自适应并限制在视口内，不要再用窄触发器限制弹层宽度的 `NSelect`

### ToolButton

工具栏图标按钮封装：`NButton quaternary` + `h-icon-btn`，统一为小圆角方块。

- 工具栏：`size="small"`，1.75rem，图标 0.875rem
- 行内操作：`size="tiny"`，1.375rem，图标 0.75rem
- 支持 `title`、`active`、`disabled`、`danger`

```vue
<ToolButton title="刷新" @click="load"><IconRefresh /></ToolButton>
<ToolButton title="收藏" size="tiny" active @click="toggle"><IconStar /></ToolButton>
```

## 图标按钮尺寸

图标按钮统一加 `h-icon-btn` 类，不使用圆形：

| 场景     | 尺寸     | 圆角     | 图标     |
| -------- | -------- | -------- | -------- |
| 工具栏   | 1.75rem  | 0.375rem | 0.875rem |
| 行内操作 | 1.375rem | 0.25rem  | 0.75rem  |
| 中等按钮 | 2rem     | 0.375rem | 0.875rem |

选中 / 开启状态统一加 `is-active`，使用强调色文字和 `--h-primary-soft` 浅底。

## 侧栏

带侧栏的窗口（笔记、文件、书签、音乐、终端、聊天）共用 `styles/sidebar.css` 的外壳，不再各自写一套宽度、标题栏和页脚：

- 结构固定为：操作栏 → 可选搜索框 → 列表（唯一滚动区）→ 可选页脚
- 操作栏 `.h-sidebar-head` 高 2.5rem，**不放标题**，左侧保持留空；操作按钮放右侧 `.h-sidebar-actions`，统一 `h-icon-btn` 工具栏尺寸（1.75rem），按钮间距 0.125rem
- 搜索框 `.h-sidebar-search` 固定在操作栏下方，仅在侧栏自身支持搜索时出现（笔记、终端、聊天）；搜索主内容区的应用不要把搜索框塞进侧栏
- 视图导航（文件「目录 / 收藏 / 最近」、音乐视图）可以横向或纵向，但项高统一 1.875rem、圆角 0.4375rem，选中态用 `--h-primary-soft` 底 + 强文字 + 主色图标，不加额外边框
- 小节操作行 `.h-sidebar-section` + `.h-sidebar-section-actions`，只放操作按钮，不放标题文字
- 整个侧栏只保留页脚上沿一条分隔线（`.h-sidebar-foot` 的 `border-top`）；操作栏、搜索框、导航与列表之间不加横线，分组之间用留白区分
- 页脚可选；有页脚时统一 `.h-sidebar-foot`，按钮用 `.h-sidebar-foot-btn`，计数徽标用 `.h-sidebar-count`，统计文字用 `.h-sidebar-foot-stats`
- 宽度由 `--h-sidebar-width`（16rem）控制，紧凑抽屉统一 `--h-sidebar-compact-width`（`min(84%, 18rem)`）；响应式规则继续写在各自窗口的 `.compact .sidebar` 里

```vue
<aside class="sidebar h-sidebar">
  <div class="side-head h-sidebar-head">
    <div class="h-sidebar-actions"><!-- 图标操作按钮 --></div>
  </div>
  <div class="h-sidebar-search"><SearchInput ... /></div>
  <!-- 列表（唯一滚动区） -->
  <footer class="h-sidebar-foot">
    <button class="h-sidebar-foot-btn"><TrashIcon /><span>回收站</span></button>
  </footer>
</aside>
```

## 按钮语义

| 场景       | 写法                                             |
| ---------- | ------------------------------------------------ |
| 主操作     | `NButton type="primary"`                         |
| 普通操作   | `NButton`                                        |
| 危险操作   | `NButton type="error"`，批量栏可加 `ghost`       |
| 文字操作   | `NButton text`                                   |
| 工具栏图标 | `ToolButton`，或 `NButton quaternary h-icon-btn` |

## 请求反馈

点击后要发请求的地方，必须让用户看到「正在处理」，并阻止重复点击。分两层处理：

### 1. 按钮级：loading + disabled

- `NButton`：绑定 `:loading`，需要时同时绑定 `:disabled`。请求返回前按钮自带转圈且不可再次点击。
- 自定义 `<button>`：绑定 `:class="{ 'h-busy': busy }"`、`:disabled="busy"` 和 `:aria-busy="busy"`。`.h-busy` 会隐藏按钮内容并在中心显示转圈。
- 多个行内操作：使用 `usePendingSet` 按 id 记录进行中状态，避免整页共用一个大 loading：

```ts
import { usePendingSet } from '@/composables/usePendingSet';

const pending = usePendingSet<string>();

async function toggle(item: Item): Promise<void> {
  if (!pending.start(item.id)) return;
  try {
    await api.toggle(item.id);
  } finally {
    pending.finish(item.id);
  }
}
```

```vue
<NButton
  size="tiny"
  :loading="pending.isPending(item.id)"
  :disabled="pending.isPending(item.id)"
  @click="toggle(item)"
>
  切换
</NButton>
```

### 2. 窗口级：每个窗口自己的顶部进度条

`utils/requestActivity.ts` 会统计「在某个窗口里刚操作过」的请求：

- 点击 / 按键后 500ms 内的写请求（POST / PUT / PATCH / DELETE）；
- 点击 / 按键后 800ms 内的读请求（GET / HEAD），覆盖搜索输入防抖。

匹配到的请求会显示在**操作所属窗口**的标题栏下方；超过 140ms 才出现，并至少显示 420ms，
避免快请求闪烁。进度条由 `WindowFrame.vue` 统一渲染，不会跨窗口串台。

- 弹窗 / 下拉菜单会被 Teleport 到 body，拿不到窗口 DOM 祖先时回退到当前聚焦窗口。
- 输入停顿后的草稿自动保存、实时事件触发的后台刷新、定时轮询不会触发。
- 独立页面（登录、分享等）没有窗口，不显示窗口进度条，依赖按钮自身的 loading / disabled。
- 列表首屏继续用 `ListSkeleton`；搜索框必须传 `:busy`，组件会在输入框底部显示自己的进度条和转圈。

因此，新增写接口或用户主动触发的读接口时不需要手动接进度条，只要保证按钮 / 搜索框有 loading 状态。
后台类请求（草稿自动保存、已读回执、播放进度、历史记录、任务与日志轮询等）在 API 层传
`{ silent: true }`，例如 `post('/chat/read', body, { silent: true })` 或
`get('/tasks/1', undefined, { silent: true })`，避免窗口进度条随后台同步闪动。

### 3. 确认弹窗

`dialog.warning({ onPositiveClick })` 直接返回 Promise（不要写 `() => { void doSomething() }`），
Naive UI 会自动给确认按钮加 loading 并阻止重复提交。

## 移动端最近任务与悬浮圆点

窄屏（视口宽度小于 768px）下提供一套专门的窗口切换入口，相关组件为 `desktop/MobileSwitcherDot.vue` 与 `desktop/MobileAppSwitcher.vue`，由 `Desktop.vue` 统一挂载。

### 悬浮圆点

- 只要打开了至少 1 个窗口就显示；没有窗口时自动隐藏。打开最近任务卡片时圆点暂时隐藏，关闭卡片后恢复。
- 位置以 `{ side: 'left' | 'right', top: number }` 存在 `localStorage` 的 `haven:mobile:switcher-dot`，默认贴右侧、屏幕高度约 62% 处；窗口尺寸变化时会重新限制在任务栏下方与底部安全区之间。
- 点击圆点打开最近任务卡片；长按约 520ms 回到桌面（最小化所有窗口），圆点保留，便于再从最近任务里恢复窗口。
- 拖动圆点超过 5px 会取消长按并进入拖动，松手后自动吸附到最近的左 / 右屏幕边缘；拖动结束的这次点击不会误打开卡片。
- 圆点通过 `@contextmenu.prevent`、`user-select: none` 和 `-webkit-touch-callout: none` 避免移动端长按弹出浏览器右键菜单；`data-no-desktop-gesture` 避免被桌面四向手势接管。

### 最近任务卡片

- 从底部弹出，按「当前激活窗口优先、其余按 z-index 倒序」排列卡片，显示图标、标题和「当前窗口 / 已最小化 / 点击切换」状态。
- 点击卡片切换并恢复对应窗口；卡片右上角 × 关闭单个窗口；点击卡片外遮罩或按 Esc 关闭卡片。
- 底部固定操作栏提供「回到桌面」（最小化所有窗口）与「全部关闭」（关闭所有窗口）；执行后自动收起卡片。
- 窗口全部关闭时自动收起卡片；从桌面端切换到窄屏之外时也会自动收起。

### 切换过渡动画

窄屏下窗口激活变化时由 `WindowFrame.vue` 添加 `.is-switching`，使用 `window-mobile-switch` 关键帧做 0.24s 的上下滑入 + 淡入动画（`translateY(1.5rem)` → `none`），不再使用左右滑动。

### 音乐歌词设置

播放器歌词面板支持翻译显示开关、对齐方式（靠左 / 居中 / 靠右）和字体大小（70%–200%），统一保存在 `localStorage` 的固定键 `haven:music:showTranslation`、`haven:music:lyricsAlign`、`haven:music:lyricsFontScale`，刷新或重开浏览器后仍然生效；不要在这些 key 后拼接每次打开窗口都会变化的 `clientId`。

### 图标与标签页

- 书签图标统一使用 `apps/bookmarks/Favicon.vue`：无本地图标时按需解析并有限重试，支持可选 `size` 调整尺寸；搜索窗的书签匹配行与最近打开书签也复用它，不再单独写死图标或字母回退。
- 文件列表的「更多操作」菜单提供「在新标签页打开」：目录新开目录标签，文件新开文件标签（视频也在标签内预览），不替换当前标签；切换前会先把当前文件草稿落盘。

## 预览

开发环境登录后访问 `/ui`，可以查看弹窗、表单字段、搜索框、按钮和批量栏的实际效果。
