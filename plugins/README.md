# Files 插件开发手册

[设计与交互指南](../docs/plugin-hig.md) · [官方目录](catalog.json) · [SDK v1 类型](sdk/files.d.ts) · [运行时架构](../docs/extension-runtime.md) · [官方插件源码](apps/)

这份手册用于创建、安装并查阅插件 API。入口选型、界面、文案与发布评审见 [Files 插件人机界面与开发设计指南](../docs/plugin-hig.md)。

管理员从「设置 → 插件 → 插件市场」安装或更新。宿主下载脚本、校验 SHA-256、编译并检查导出钩子，验证通过后热生效。已安装脚本可以离线加载，网络存储和在线服务依赖各自的连接。

## 1. 快速上手

每个插件是一个 UTF-8 编码的 TypeScript（可擦除类型）或 JavaScript ES 模块，最大 **256 KiB**，在 Go 内嵌的 [MoeJS](https://github.com/MoeForge/moejs) 沙箱中同步执行。每次调用使用全新隔离环境，**无需 npm、Node、打包构建或 DOM**。编辑器加载 [sdk/files.d.ts](sdk/files.d.ts) 即可获得完整类型提示。

```ts
function t(ctx: Files.Context, zh: string, en: string): string {
  return ctx.locale.toLowerCase().startsWith('zh') ? zh : en;
}

export function run(ctx: Files.Context): Files.Result {
  for (let attempt = 0; attempt < 3; attempt++) {
    const old = ctx.store.get<number>('count');
    const count = (old ?? 0) + 1;
    if (ctx.store.compareAndSet('count', old, count)) {
      return ctx.ui.detail({
        title: t(ctx, '计数器', 'Counter'),
        metadata: [{ label: t(ctx, '累计运行次数', 'Run Count'), value: String(count), copy: true }],
        toast: { title: t(ctx, `已记录第 ${count} 次运行`, `Recorded run #${count}`), tone: 'success' },
      });
    }
  }
  return ctx.ui.toast(t(ctx, '记录刚刚发生变化，请重试', 'State changed, please retry'), 'warning');
}
```

将上面的脚本保存为 `extensions/counter/index.ts`，并在同目录添加以下 `manifest.json`。

```json
{
  "api": 1,
  "id": "counter",
  "version": "1.0.0",
  "name": "计数器",
  "description": "记录命令的累计运行次数。",
  "tags": ["productivity"],
  "permissions": ["store"],
  "actions": [
    { "id": "count", "label": "记录一次", "kind": "background", "slots": ["command"] }
  ],
  "i18n": {
    "en": {
      "name": "Counter",
      "description": "Count how many times the command runs.",
      "actions": { "count": "Record Run" }
    }
  }
}
```

将仓库根目录设为 `FILES_PLUGIN_DEV`，在「本地开发目录」安装，再从 `⌘K` 触发「记录一次」。检查计数能否在再次运行后保留。

---

## 2. 清单规范（`manifest.json` / `catalog.json`）

清单支持两种分发形态：
- **Raycast 风格扩展仓库（推荐，零手工哈希）**：仓库下放置 `extensions/<id>/manifest.json` 与入口脚本（默认 `index.ts`，可用 `"entry"` 指定），宿主拉取后自动计算并锁定 SHA-256。
- **集中式目录（官方目录沿用）**：单个 `catalog.json`（`schema: 1`，最多 128 项 / 512 KiB）列出每个插件的 `file` 与 `sha256`。

### 核心字段一览

| 字段 | 说明 | 必须导出的钩子 |
| --- | --- | --- |
| `api` / `id` / `version` | `api` 固定为 `1`；`id` 匹配 `^[a-z][a-z0-9_-]{0,63}$`（不能为 `local`）；`version` 为三段语义版本 | — |
| `name` / `description` | 默认语言名称（≤128 字节）与简介（≤1024 字节） | — |
| `icon` / `mountIcon` / `mountedIcon` | 插件主图标与侧栏挂载点图标（未挂载 / 已挂载两态，均从宿主安全图标库中选取，如 `server`、`globe`、`database`、`shield`、`shield-check`、`hard-drive`、`folder-lock` 等；用户可在侧栏右键任意挂载点自行覆盖图标） | — |
| `tags` | **官方精选标签数组**（最多 4 个，不可自造标签），用于市场分类筛选 | — |
| `i18n` | 清单静态文案的多语言覆盖表（见第 4 节） | — |
| `permissions` | 权限白名单：`files.metadata`、`files.read`、`files.write`、`store`、`collections`、`cache`、`secrets`、`events`、`vault`、`services`、`exec`、`network`、`storage.{smb,webdav,s3,vault}` | — |
| `fields` / `labelKey` | 声明设置/连接表单字段（≤32 项）；`labelKey` 指定默认连接显示名字段 | 可选 `settings(ctx)` |
| `actions` | 命令数组（最多 32 项，字段包括 `id`、`label`、`submenu`、`hotkey`、`kind`、`slots`、`localities`、`multiple`、`extensions`、`background`、`threshold`） | `run(ctx)`（可选 `matches(ctx)`、`background(ctx)`） |
| `preview` | 接管预览的扩展名列表（如 `["cbz", "cbr", "cbt"]`） | `onOpen(ctx)`（可选 `match(ctx)`、`onBeforeClose(ctx)`、`onClose(ctx)`） |
| `thumbnails` | 提供列表/网格封面缩略图的扩展名列表（如 `["psd", "psb", "ai", "indd"]`），返回 `data:image/(png\|jpeg\|webp);base64,...` （URL ≤3 MiB），自动复用宿主缓存与 ETag | `onThumbnail(ctx)` |
| `fileTypes` | 声明 ZimaOS 统一风格文件徽章图标（`extensions`、`label` ≤6 字节、`tone` 10 种内置色板） | — |
| `page` | 侧栏「工作区」页面标题 | `page(ctx)` |
| `events` | 订阅事件：`created`、`updated`、`moved`、`trashed`、`restored`、`jobCompleted`、`jobFailed`（需声明 `"events"` 权限） | `onEvent(ctx)` |
| `provider` | 声明存储提供方（需且仅需声明一项 `storage.*` 权限） | `list(ctx)`、`read(ctx)` |

可用槽位 `slots`：`menu`（右键菜单）、`selection`（多选操作栏）、`background`（空白处菜单）、`toolbar`（顶部工具栏）、`inspector`（详情面板）、`preview`（预览操作栏）、`result`（任务结果后续操作）、`settings`（设置页）、`page`（独立页面顶栏）、`command`（命令面板）。

### 存储位置上下文模型（`ctx.location`、`item.ext` 与 `action.localities`）

在 Files 中，**本地文件、SMB/WebDAV、S3 对象存储与 VeraCrypt 加密卷都是「文件」**，共享统一的右键上下文与跨位置剪贴板。宿主不再一刀切隐藏远程文件上的插件，而是通过四个正交维度把当前存储特征交给插件（`ctx.location`），并自动在每个 `ctx.items[i]` 上注入规范化小写扩展名 `item.ext`（如 `"pdf"`、`"hc"`、`"md"`，目录或无后缀为 `""`）：

| 维度 | 取值 | 含义与典型代表 |
| --- | --- | --- |
| `locality` | `'local'` / `'remote'` / `'virtual'` | `local`：本地磁盘；`remote`：网络协议（SMB / WebDAV / S3）；`virtual`：虚拟挂载容器（VeraCrypt `.hc`） |
| `speed` | `'fast'` / `'slow'` | `fast`：低延迟随机访问（本地盘、本地加密卷）；`slow`：网络高延迟 I/O（SMB / WebDAV / S3） |
| `medium` | `'posix'` / `'block'` / `'network'` / `'object'` / `'vault'` | 存储介质语义（POSIX 文件系统 / 块设备 / 网络共享 / 对象存储 / 加密容器） |
| `capabilities` | `'read'` `'write'` `'randomRead'` `'localFD'` `'trash'` `'versions'` `'share'` | 当前位置支持的底层能力；需要本机 OS 文件描述符（`ctx.files.*`、`ctx.exec`、`ctx.services`、`ctx.vault`）的操作受 `localFD` 能力保护 |

插件可通过**声明式快筛 + 运行时 `if` 细筛**两级控制是否出现在右键菜单中：

1. **清单声明 `action.localities`**（缺省默认 `["local"]`，零 JS 开销）：
   ```json
   {
     "id": "path",
     "label": "复制路径",
     "kind": "any",
     "slots": ["menu", "selection"],
     "localities": ["local", "remote", "virtual"]
   }
   ```
2. **运行时钩子 `matches(ctx)` / `background(ctx)` 自由 `if` 判断**：
   ```ts
   export function matches(ctx: Files.Context): boolean {
     const item = ctx.items[0];
     if (!item || item.directory) return false;
     // 按扩展名判断
     if (!['json', 'md', 'txt'].includes(item.ext)) return false;
     // 慢速网络存储上跳过超大文件
     if (ctx.location.speed === 'slow' && item.size > 10 * 1024 * 1024) return false;
     // 需要本机 FD 的 CLI 工具显式检查能力
     // if (!ctx.location.capabilities.includes('localFD')) return false;
     return true;
   }

   export function background(ctx: Files.Context): boolean {
     // 慢速远程盘降低入队阈值
     const limit = ctx.location.speed === 'slow' ? 1 << 20 : 8 << 20;
     return ctx.items.some((i) => i.size >= limit);
   }
   ```

---

## 3. 官方标签体系（`tags`）

为了保证插件市场分类统一、不出现杂乱自造标签，Files 由官方维护**精选标签白名单**（定义于 [plugins/i18n.go](i18n.go)）。插件在清单中通过 `tags` 从下列 ID 中选择 **1–4 个**（推荐填写。宿主允许省略，最多 4 个，非法或重复标签会拒绝加载）：

| 标签 ID | 中文显示名 | English | 适用插件示例 |
| --- | --- | --- | --- |
| `storage` | 存储与挂载 | Storage | SMB、WebDAV、S3、VeraCrypt |
| `security` | 加密与安全 | Security | VeraCrypt、SHA-256 校验 |
| `productivity` | 效率工具 | Productivity | 剪贴板、文件备注、文件活动 |
| `analysis` | 分析与统计 | Analysis | 空间分析、重复文件查找、大小统计 |
| `media` | 媒体与阅读 | Media | EPUB 阅读器、漫画阅读器、Adobe 设计稿预览 |
| `developer` | 开发与文本 | Developer | 文本与对比工具 |
| `backup` | 备份与同步 | Backup | S3、Restic 备份 |
| `automation` | 后台任务 | Background Jobs | 支持 `background(ctx)` 或远程后台传输的插件 |

```json
{
  "id": "checksum",
  "tags": ["security", "automation"]
}
```

前端插件市场顶部会自动渲染官方标签筛选条，点击任意标签或卡片上的标签即可按类别过滤，并可与搜索关键词组合使用。

---

## 4. 插件国际化规范（`i18n` + `ctx.locale`）

Files 将插件文案分为**两层**处理，兼顾零运行时开销与完整多语言体验：

### 第一层：清单静态文案（`manifest.i18n`）

插件名称、简介、侧栏页面名、设置字段标题/提示、右键菜单动作名，统一声明在清单的 `i18n` 对象中，键为标准 BCP-47 语言码（如 `"en"`、`"zh-CN"`、`"ja"`，最多 16 种语言）：

```json
{
  "id": "checksum",
  "name": "SHA-256 校验",
  "description": "对一个或多个文件进行流式校验。大文件自动进入任务列表。",
  "tags": ["security", "automation"],
  "actions": [
    { "id": "hash", "label": "计算 SHA-256", "kind": "file", "slots": ["menu", "selection", "inspector"], "multiple": true, "threshold": 8388608 }
  ],
  "i18n": {
    "en": {
      "name": "SHA-256 Checksum",
      "description": "Stream-hash one or more files. Large files run automatically in Background Jobs.",
      "actions": {
        "hash": "Compute SHA-256"
      }
    }
  }
}
```

如插件带 `fields` 和 `page`，同样可按 key 覆盖：

```json
"i18n": {
  "en": {
    "name": "File Activity",
    "description": "Track recent file changes and background jobs.",
    "page": "Activity",
    "fields": {
      "limit": { "label": "Recent Items Limit", "hint": "1 to 80" }
    },
    "actions": {
      "recent": "Recent Activity"
    }
  }
}
```

**宿主解析与安全规则：**
1. 宿主从请求头 `Accept-Language`（或显式查询参数 `?lang=en`）解析语言，按 **`zh-CN` → `zh` → 默认清单字段**（或 **`en-US` → `en` → 默认清单字段**）回退。
2. 校验阶段会确认 `fields` 与 `actions` 里的每个 key 均存在于基础清单中，避免拼写漂移。
3. **Revision 稳定性**：宿主始终基于**原始未本地化的清单**计算 `revision` 与校验和，因此用户切换浏览器语言不会导致已安装插件版本失效或触发误更新。

### 第二层：运行时动态句子（`ctx.locale`）

插件执行期生成的动态标题、正文、Toast、表单校验错误与后台任务进度文案，通过宿主自动注入的 **`ctx.locale`**（来自当前请求的语言，如 `"zh-CN"` / `"en-US"`）进行分支：

```ts
const MESSAGES = {
  zh: {
    title: '校验结果',
    done: '校验完成',
    copy: '复制摘要',
    empty: '请选择至少一个文件',
  },
  en: {
    title: 'Checksum Result',
    done: 'Checksum complete',
    copy: 'Copy Digest',
    empty: 'Please select at least one file',
  },
} as const;

function msg(ctx: Files.Context) {
  return ctx.locale.toLowerCase().startsWith('zh') ? MESSAGES.zh : MESSAGES.en;
}
```

对于带插值的句子，推荐使用小型字典函数而非拼接语序固定的碎片，确保不同语种语序自然：

```ts
function fmtCopied(ctx: Files.Context, count: number) {
  return ctx.locale.toLowerCase().startsWith('zh')
    ? `已处理 ${count} 个文件`
    : `Processed ${count} ${count === 1 ? 'file' : 'files'}`;
}
```

---

## 5. 设置表单与凭据（ONE WAY 持久化）

在清单中通过 `fields` 声明设置表单（最多 32 项），宿主自动渲染并完成基础校验与 1Password 误触发屏蔽：

- **支持类型**：`text`、`number`（整数）、`password`（严禁设 `default` 或作 `labelKey`）、`url`（仅 HTTPS 或本机回环 HTTP）、`select`（配 `options`）、`checkbox`（`"true"` / `"false"`）。
- **自定义校验 `settings(ctx)`**：保存前宿主调用 `settings(ctx)`，`ctx.profile` 为清理后的非密码字段；不合法直接 `throw Error('原因')` 阻断保存。
- **ONE WAY 凭据持久化**：连接密码永不进入 `ctx.profile`；只要服务端配置了 `FILES_MASTER_KEY`，保存/连接时宿主**始终**以 AES-GCM 绑定账号与插件 ID 加密落盘，不再提供「仅保存 / 5 分钟临时密码」的分裂流程。
- **业务机密**：插件自身 API Token 声明 `"secrets"` 权限并调用 `ctx.secrets.get/set/delete`（每插件最多 64 条，每条 ≤ 16 KiB）。

---

## 6. 宿主受控 UI 组件库（`ctx.ui.*`）

插件禁止输出 HTML/CSS/脚本，全部通过 `ctx.ui.*` 返回严格校验的结构化视图（宿主自动适配浅色/深色主题、键盘导航与移动端布局）：

| 接口 | 用途与关键特性 |
| --- | --- |
| `ctx.ui.list(spec)` | 可搜索列表（合计 ≤2000 项，≤64 组 `sections`），支持 `icon`、`tags`（≤6 个）、行内 `action`/`actions`、右侧分栏 `detail`、`empty` 空状态 |
| `ctx.ui.detail(spec)` | 结构化详情页，支持 `subtitle`、`metadata`（≤48 项，含一键 `copy`、`tags`、原生 `progress: 0..100` 进度条）、`body`（≤256 KiB，`code: true`）与底部 `actions`（≤12 个，支持 `confirm`） |
| `ctx.ui.form(spec)` | 受控表单（1–32 项，`text`/`password`/`textarea`/`number`/`checkbox`/`select`），提交后以 JSON 字符串传入 `ctx.input` |
| `ctx.ui.grid(spec)` | 2–4 列指标/卡片网格（≤500 项），支持 `value`、`progress`、`tags`、`searchPlaceholder` |
| `ctx.ui.media(spec)` | 图片、漫画、视频与音频预览；使用符合校验的宿主媒体地址或图片 data URL，最多 64 个 `slides` |
| `ctx.ui.toast(title, tone?)` | 顶部通知条（`info` / `success` / `warning` / `danger`），所有视图均支持附带 `toast` |
| `ctx.ui.prompt` / `table` / `message` / `copy` | 轻量兼容接口（如 `ctx.ui.prompt(msg, true)` 收集单个口令） |

- **结构化视图图标（19 种）**：`file`、`folder`、`book`、`archive`、`clock`、`tag`、`key`、`link`、`check`、`alert`、`code`、`server`、`search`、`info`、`image`、`layers`、`film`、`palette`、`book-open`。
- **标签色阶（5 种）**：`neutral`、`accent`、`success`、`warning`、`danger`。
- **宿主联动指令**：
  - `ActionItem.navigate?: string[]`：点击行内按钮或详情按钮直接跳转至本地目标目录并关闭弹窗；
  - `Result.refresh?: boolean`：文件写入/重命名完成后通知前端刷新当前目录列表；
  - `Result.navigate?: string[]`：执行完成后直接跳转到指定本地目录。

### 多级子菜单、快捷键与 `⌘K` 命令/全局搜索

- **无限级右键子菜单**：在 `action` 中声明 `submenu: ["一级", "二级", ...]`（不限层级），宿主自动合并同名分支并渲染悬浮子菜单（移动端自动折叠展开）；英文译文在 `i18n.en.submenus[actionId]` 提供等长数组。
- **插件快捷键（TanStack Hotkeys）**：在 `action` 中声明 `hotkey: "Mod+Shift+C"`（必须包含至少一个主修饰键 `Mod`/`Control`/`Alt`/`Meta` + 按键），宿主自动按系统格式化（macOS 显示 `⇧⌘C`、Windows/Linux 显示 `Ctrl+Shift+C`）、检测全局冲突，并允许用户在 `?` 速查表或「偏好设置 → 快捷键」中重新录制或解绑。
- **接入 `⌘K` 命令面板**：在 `kind: "background"` 动作的 `slots` 中加入 `"command"`，即可在 `⌘K` 全局命令面板中模糊搜索并一键触发。
- **接入 `⌘K` 全局搜索**：清单声明 `"search": true` 并导出 `onSearch(ctx): { hits: Files.SearchHit[] }`（只读 `store`/`collections`/`cache`，2 秒超时，单次最多返回 50 条），搜索结果会与本地文件并行呈现在 `⌘K` 对话框中。

### 受控写文件、二进制读取与媒体元信息

- **受控写操作（需声明高危权限 `"files.write"`）**：仅在 `run` / `onOpen` / `page` 阶段可用，严格限制在当前本地选区或目录且禁止写入 `.files-*` 内部路径：
  - `ctx.files.writeText(name, content, overwrite?)`（≤ 4 MiB UTF-8，原子落盘）
  - `ctx.files.writeBase64(name, base64OrDataUrl, overwrite?)`（≤ 16 MiB 解码后字节，支持 `data:...;base64,`）
  - `ctx.files.mkdir(name)` / `ctx.files.rename(index, newName)`（完整触发 `created` / `updated` / `moved` 文件事件）
- **二进制读取与媒体探测（`"files.read"`）**：
  - `ctx.files.readBase64(index, offset?, length?)`（单次最多 2 MiB 分块 Base64 读取）
  - `ctx.files.mediaInfo(index)`（通过宿主 `ffprobe` 返回音视频编解码、分辨率、时长与字幕轨信息）

---

## 7. 后台任务机制（`background` 与 `ctx.jobs`）

### 插件任务入队

`kind: "background"` 匹配空选区。交互式动作在前台完成确认后再显式入队，自动入队动作不能在前台接收非空 `input`。完整流程见 [多步流程与确认](../docs/plugin-hig.md#多步流程与确认)。

满足以下任一条件即进入 `jobs.go` 异步任务队列（持久化在 `files_jobs`，最多 3 个并发槽位，单任务 30 分钟超时，支持取消与重试）：
1. 清单 `action` 设置 `"background": true`；
2. 清单 `action` 设置 `"threshold": 8388608`（任意选中文件达到阈值自动入队）；
3. 导出 `background(ctx): boolean` 动态决定；
4. 在交互式表单或确认步骤完成后，由 `run(ctx)` / `page(ctx)` 返回 `ctx.jobs.enqueue(input, label?)` 主动转入后台队列（`input` 非空，最多 8192 字节）。

### 网络流式上传（`ctx.http.fetch`）
拥有 `"network"` 权限的插件可通过 `ctx.http.fetch(url, options)` 直接流式上传当前选中的本地文件（需 `localFD` 能力，不接受绝对路径）：
- **整文件或分片流式上传**：传 `fileIndex`（可选 `fileOffset` / `fileLength`，自动设置准确 `Content-Length`），适合预签名 PUT / 分片直传；
- **有序 Multipart 表单上传**：传 `fileIndex` + `multipart: { fileField, fileName?, fileContentType?, fields?, afterFields? }`，`fields` 按数组顺序严格排在文件段之前，通过 `io.Pipe` 零内存缓冲流式传输；
- **多 Cookie 返回**：响应对象包含 `setCookies: string[]`，便于对接基于会话 Cookie 的自托管服务。

任务循环内定期调用 `ctx.jobs.report(percent, label)` 与 `ctx.jobs.cancelled()`：

```ts
export function background(ctx: Files.Context): boolean {
  return ctx.items.length > 1 || (ctx.items.length === 1 && ctx.items[0].size > 8 * 1024 * 1024);
}

export function run(ctx: Files.Context): Files.Result {
  const items: Files.ListItem[] = [];
  for (let i = 0; i < ctx.items.length; i++) {
    if (ctx.jobs.cancelled()) return {};
    ctx.jobs.report(Math.floor((100 * i) / ctx.items.length), ctx.items[i].name);
    const hash = ctx.files.hash(i);
    items.push({ title: ctx.items[i].name, subtitle: hash, icon: 'check', action: { label: '复制', copy: hash } });
  }
  ctx.jobs.report(100, '完成');
  return ctx.ui.list({ title: '校验结果', items });
}
```

### 存储提供方（Provider）原生后台传输
声明 `provider: true` 的存储插件（SMB / WebDAV / S3 / VeraCrypt）**自动获得宿主级传输与读写能力**，插件脚本本身只需导出 `list(ctx)` 与 `read(ctx)`：
- **远程 ↔ 本地双向复制**：单文件、多选、整个文件夹递归复制自动走 `jobs.go` 后台任务流式落盘（实时字节百分比 + 速率 + 取消/重试），无 32 MiB 上限；
- **流式下载与媒体预览**：`GET /api/media/download` 与 `GET /api/media/stream` 直出流式内容；
- **完整写操作**：上传（`rclone rcat` / FAT 流式写入）、新建文件/文件夹、在线文本编辑（≤4 MiB）、重命名与删除。

---

## 8. 持久化、安全边界与预算

| 接口 | 用途与约束 |
| --- | --- |
| `ctx.store.get/set/delete/keys` | 持久键值，每插件 ≤64 键，支持 `batch` 原子批写与 `compareAndSet` 乐观锁 |
| `ctx.collections.get/set/delete/list` | 集合记录，跨集合 ≤1024 项，按 UTF-8 字节序分页（`limit` ≤100） |
| `ctx.cache.get/set/delete` | 临时缓存 ≤64 条，TTL `1..86400` 秒 |
| `ctx.secrets.get/set/delete` | 加密机密 ≤64 条，需 `"secrets"` 权限与 `FILES_MASTER_KEY` |

- 存储键必须是合法 UTF-8 单段名且 ≤ **128 字节**。每条 JSON 值 ≤ **16 KiB**；单次调用内存上限 **64 MiB**、宿主回调 ≤ **512 次**、累计回调传输 ≤ **24 MiB**（声明 `files.write` 时为 **48 MiB**）。
- 读取和重命名使用 `ctx.items` 的索引（最多选中 128 项），新建和写入使用当前目录中的单段名；`exec`（通过 `{fd}`/`{file}` 只读传参）与 `network`（仅 HTTPS 或本机回环 HTTP）需在清单声明并在安装弹窗中由管理员明确确认。
- 卸载插件默认保留数据并锁定原来源，防止恶意换源窃取数据；如需换源，可在「已安装」底部显式清除保留数据。

---

## 9. 本地调试、发布与安装

### 本地开发调试
启动 Files 时设置 `FILES_PLUGIN_DEV=/path/to/your-repo`，插件市场的「来源」会自动出现「本地开发目录」，修改代码后直接刷新并重装即可验证。

### 方式一：Raycast 风格扩展仓库（推荐）

```text
extensions/
  my-plugin/
    manifest.json   # id、name、version、description、tags、i18n、permissions、fields、actions
    index.ts        # 纯 TypeScript / JavaScript 实现
```

1. 管理员在「设置 → 插件 → 来源」添加 `owner/repo` 或 `https://git.example.com/owner/repo`（自建站点需在 `FILES_PLUGIN_ORIGINS` 配置对应 origin 或 `*`）。
2. 公开仓库可免令牌读取；私有仓库在刷新该来源时和安装或更新脚本时填写请求用访问令牌（不落库）。
3. 发布时递增 `version` 并推送。管理员点击「检查更新」刷新来源，宿主根据安装 `revision` 的变化提示更新。

### 方式二：集中式 `catalog.json` 目录（官方目录）

1. 保持 `id` 稳定，直接更新该插件唯一的 `apps/<id>/index.ts`（线上只保留当前状态，不保留历史版本文件，历史变更由 Git 追踪）。
2. 更新 `plugins/catalog.json` 中的 `version`、`file`（固定为 `apps/<id>/index.ts`）、`sha256`（`sha256sum` 计算）、`tags`（从官方白名单选择）与 `i18n`。
3. 运行校验命令：
   ```bash
   make check-plugins && go vet ./... && go test -race -count=1 ./plugins/...
   ```

## SDK v2 capabilities

Existing extensions keep `api: 1` and `ctx.protocol === 1`. The following
features are additive.

### Interactive sessions and local path selection

Use `ctx.session.get/set/delete/clear` from interactive `run`, `page`, and
`onOpen` hooks. Keys follow the existing segment rules. A session holds 32
JSON values of up to 16 KiB each. The host scopes it to the account, plugin,
installed revision and current view flow, then drops it on close or after
15 minutes of inactivity. Session values are transient. The client implements
`back: true` by restoring the previous view without invoking a hook.

```ts
export function run(ctx: Files.Context) {
  if (ctx.pickedPaths) {
    const title = ctx.session.get<string>("title") || "Export";
    return ctx.ui.message(ctx.pickedPaths.map((path) => path.join("/") || "/").join(", "), title);
  }
  ctx.session.set("title", "Export destination");
  return ctx.ui.pickPath({
    title: "Choose an export folder",
    mode: "directory",
    initialPath: ctx.directory,
    submitLabel: "Use this folder",
  });
}
```

The picker works with `directory`, `file` and `any` modes. Set
`multiple: true` to accept up to 128 paths. Submission calls the original
hook and action with their original items and a new `ctx.pickedPaths` array.
The root is represented as `[]`. The host checks each selected path against
the account's read policy and scoped local root, including its entry type.
Cancel restores the previous view or closes a first-step dialog. Filesystem
SDK operations continue to apply their own path and permission checks.

### Custom views

Declare `ui.custom` in `permissions`, then return `ctx.ui.custom(spec)`.

```ts
export function run(ctx: Files.Context) {
  if (ctx.input === "refresh") return ctx.ui.message("Refreshed");
  return ctx.ui.custom({
    title: "Item summary",
    height: 240,
    data: { count: ctx.items.length },
    html: `<p id="summary"></p><button id="refresh">Refresh</button>
      <script>
        addEventListener('files:data', ({ detail }) => {
          document.querySelector('#summary').textContent = String(detail.count);
        });
        document.querySelector('#refresh').onclick = () =>
          parent.postMessage({ type: 'action', value: 'refresh' }, '*');
      </script>`,
    actions: [{ label: "Refresh", value: "refresh" }],
  });
}
```

The host renders a `srcdoc` iframe with an opaque origin and
`sandbox="allow-scripts"`. The iframe CSP allows inline scripts and styles,
data or blob images, and data fonts. It blocks network subresources. The
sandbox blocks forms, popups and top-level navigation. A fixed host frame
relays messages so the app's own CSP stays in effect. The iframe receives
deep-frozen data through `files:data`. It can also read it from
`window.filesData` after that event. The host checks the iframe source and
looks up its action value in the view's declared actions. Pass only data the
view should render. HTML is limited to 256 KiB. Height
defaults to 480 px and supports 160–1200 px.

### Schedules

Declare `schedule` in `permissions` and list tasks in the manifest.

```json
{
  "permissions": ["schedule", "store"],
  "schedules": [
    { "id": "daily-audit", "label": "Daily audit", "defaultCron": "0 3 * * *" }
  ]
}
```

```ts
export function onSchedule(ctx: Files.Context) {
  if (ctx.scheduleId === "daily-audit") {
    ctx.store.set("lastAudit", new Date().toISOString());
  }
}
```

Administrators can configure and enable each task under **Plugins → Installed
→ Settings**. Use five-field cron in UTC. A new installed revision requires
explicit opt-in. **Run once** runs the hook independently of recurrence.
Runs use the current permissions of the installing administrator, without
interactive selections. Manual and timed runs share a per-task lock, and
the host records the outcome in account activity. The timeout defaults to
60 seconds. Operators can set `FILES_PLUGIN_SCHEDULE_TIMEOUT_SEC` to a whole
number of seconds from 1 to 600. The scheduler checks each minute while the
host is running.
