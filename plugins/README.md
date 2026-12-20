# Files 插件开发

[官方目录](catalog.json) · [SDK v1 类型](sdk/files.d.ts) · [运行时契约](../docs/extension-runtime.md) · [官方插件源码](apps/)

Files 只内置本地文件系统。管理员打开插件市场时，宿主先显示最近一次成功获取的目录，再从 GitHub 读取 [catalog.json](https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/catalog.json) 或从已添加的扩展仓库自动发现 `extensions/*/manifest.json`。确认安装或更新后，宿主下载所选脚本、核对 SHA-256、编译并检查导出函数，然后在事务中保存，无需重启应用。断网时已安装的插件仍可加载，访问远程服务仍需网络。

## 快速上手

每个版本是一个 UTF-8 编码的 JavaScript 或可擦除类型 TypeScript ES 模块，最大 256 KiB，在 Go 内的 [MoeJS](https://github.com/MoeForge/moejs) 隔离实例中同步执行。每次调用使用全新环境，无需 npm、Node、DOM 或外部依赖。编辑器加载 [files.d.ts](sdk/files.d.ts) 即可获得完整类型提示。

```ts
export function run(ctx: Files.Context): Files.Result {
  for (let attempt = 0; attempt < 3; attempt++) {
    const old = ctx.store.get<number>('count');
    const count = (old ?? 0) + 1;
    if (ctx.store.compareAndSet('count', old, count)) {
      return ctx.ui.detail({
        title: '计数器',
        metadata: [{ label: '累计运行次数', value: String(count), copy: true }],
        toast: { title: '已记录第 ' + count + ' 次运行', tone: 'success' },
      });
    }
  }
  return ctx.ui.toast('记录刚刚发生变化，请重试', 'warning');
}
```

## 1. 插件注册（`manifest.json` / `catalog.json`）

清单支持两种形态：
- **Raycast 风格扩展仓库**（推荐）：在仓库的 `extensions/<id>/manifest.json` + 入口脚本（默认 `index.ts`，可用 `"entry"` 指定）中声明，宿主自动计算 SHA-256。
- **集中式目录**（官方目录沿用）：在 `catalog.json`（`schema: 2`，最多 128 项 / 512 KiB）中额外提供 `file` 与 `sha256`。

核心清单字段与对应导出钩子：

| 清单字段 | 说明 | 必须导出的钩子 |
| --- | --- | --- |
| `api` / `id` / `version` / `name` / `description` | 协议版本固定为 `1`；`id` 为小写标识（`^[a-z][a-z0-9_-]{0,63}$`）；`version` 为三段语义版本 | — |
| `permissions` | 权限白名单：`files.metadata`、`files.read`、`store`、`collections`、`cache`、`secrets`、`events`、`vault`、`services`、`exec`、`network`、`storage.{smb,webdav,s3}` | — |
| `actions` | 交互命令数组，每项含 `id`、`label`、`kind`（`file`/`directory`/`any`/`background`）、`slots`、`multiple`、`extensions`、`background`、`threshold` | `run(ctx)`（可选 `matches(ctx)`、`background(ctx)`） |
| `preview` | 接管预览的扩展名数组（如 `["epub"]`）；打开失败时宿主自动回退系统预览 | `onOpen(ctx)`（可选 `match(ctx)`、`onBeforeClose(ctx)`、`onClose(ctx)`） |
| `page` | 在侧栏注册独立页面的标题（如 `"文件活动"`、`"文件备注"`） | `page(ctx)` |
| `events` | 订阅文件/任务事件：`created`、`updated`、`moved`、`trashed`、`restored`、`jobCompleted`、`jobFailed`（需声明 `"events"` 权限） | `onEvent(ctx)` |
| `provider` / `labelKey` | 声明远程存储提供方（需且仅需声明一项 `storage.*` 权限）；`labelKey` 指定默认连接显示名对应的非密码字段 | `list(ctx)`、`read(ctx)` |

操作槽位（`slots`）可选：`menu`（右键菜单）、`selection`（多选操作栏）、`background`（空白处菜单）、`toolbar`（顶部工具栏）、`inspector`（详情面板）、`preview`（预览窗口操作栏）、`result`（任务结果后续操作）、`settings`（设置页）和 `page`（独立页面顶部栏）。任务结果只对仍与原版本匹配的输入提供后续操作。

```json
{
  "api": 1,
  "id": "demo",
  "name": "示例插件",
  "version": "1.0.0",
  "description": "演示 actions、page、events 与设置字段注册",
  "permissions": ["files.read", "collections", "events"],
  "page": "示例页",
  "fields": [
    { "key": "limit", "label": "显示条数", "type": "number", "required": true, "default": "20", "hint": "1 到 80" }
  ],
  "actions": [
    { "id": "inspect", "label": "检查文件", "kind": "file", "slots": ["menu", "selection", "inspector"], "multiple": true, "extensions": ["txt", "md"] }
  ],
  "events": ["created", "moved"]
}
```

## 2. 设置表单与凭据（`fields`、`settings(ctx)`、`ctx.profile`、`ctx.secrets`）

在清单中通过 `fields` 声明设置表单（最多 32 项），宿主自动渲染表单并执行基础类型校验：

- **支持的字段 `type`**：`text`、`number`（整数）、`password`（严禁设 `default` 或作为 `labelKey`）、`url`（HTTPS 或本机回环 HTTP）、`select`（需提供 `options: [{ label, value }]`）、`checkbox`（值为 `"true"` / `"false"`）。
- **自定义校验 `settings(ctx)`**：用户保存设置或建立连接前，宿主先完成基础类型检查，再调用可选的 `settings(ctx)` 钩子。此时 `ctx.profile` 包含清理后的所有非密码字段（字符串键值对）；若参数不合法直接 `throw Error('原因')` 即可阻断保存并提示用户。
- **读取配置 `ctx.profile`**：普通插件在 `run` / `page` / `onOpen` 等钩子中可通过 `ctx.profile` 读取已保存的非密码配置（远程存储插件在 `list`/`read` 中读取当前连接的配置）。
- **密码与机密存储**：
  - 声明了 `type: "password"` 的连接凭据由宿主单独隔离管理，**永不进入 `ctx.profile`**；若运维配置了 `FILES_MASTER_KEY` 且用户勾选「加密保存」，宿主以 AES-GCM 绑定账号与插件 ID 加密落盘，否则仅保存在本次会话内存且闲置 5 分钟自动清除。
  - 插件自身的业务机密（如第三方 API Token）应声明 `"secrets"` 权限并使用 `ctx.secrets.get/set/delete`（最多 64 条，每条最大 16 KiB，依赖 `FILES_MASTER_KEY`）。

```ts
export function settings(ctx: Files.Context) {
  const limit = Number(ctx.profile.limit || 20);
  if (!Number.isInteger(limit) || limit < 1 || limit > 80) {
    throw Error('显示记录数需为 1 到 80 的整数');
  }
}
```

## 3. 宿主受控 UI 组件库（`ctx.ui.*`）

插件不允许输出 HTML、CSS 或脚本，必须通过 `ctx.ui.*` 返回严格类型化的视图结构。宿主在 Go 侧（`ui_validate.go`）统一校验字段长度、枚举值与边界，并由前端 SolidJS 统一渲染：

| 组件接口 | 用途与关键特性 |
| --- | --- |
| `ctx.ui.list(spec)` | 可搜索列表（最多 2000 项，支持 `items` 或最多 64 组 `sections`）。每项支持语义 `icon`、彩色 `tags`（最多 6 个）、行内 `action`/`actions`、右侧分栏 `detail`、空状态 `empty` 与键盘上下键/回车交互 |
| `ctx.ui.detail(spec)` | 结构化详情页，支持 `subtitle`、键值 `metadata`（最多 48 项，支持一键 `copy`、`tags` 与 `progress: 0..100` 宿主原生进度条）、正文/代码块（`body` 最大 256 KiB，`code: true`）与底部操作栏 `actions`（最多 12 个，支持 `confirm` 二次确认） |
| `ctx.ui.form(spec)` | 多字段受控表单（1–32 项，支持 `text`、`password`、`textarea`、`number`、`checkbox`、`select`），支持 `defaultValue`（密码字段禁设默认值）、`placeholder`、`hint`、`required`。提交时表单值序列化为 JSON 字符串传入 `ctx.input` |
| `ctx.ui.grid(spec)` | 2–4 列指标/卡片网格（最多 500 项），支持 `icon`、`value`、`subtitle`、`progress: 0..100`、`tags`、`action` 与 `searchPlaceholder` 实时筛选 |
| `ctx.ui.toast(title, tone?)` | 触发顶部通知条（`tone`: `'info' \| 'success' \| 'warning' \| 'danger'`）；任意 `list`/`detail`/`form`/`grid` 视图也可通过 `toast` 字段附带通知 |
| `ctx.ui.prompt` / `table` / `message` / `copy` | 轻量结果视图，继续完全兼容（如 `veracrypt` 使用 `ctx.ui.prompt(msg, true)` 收集纯文本口令供 `ctx.vault.inspect` 使用） |

- **固定图标枚举（14 种）**：`file`、`folder`、`book`、`archive`、`clock`、`tag`、`key`、`link`、`check`、`alert`、`code`、`server`、`search`、`info`。
- **标签色阶枚举（5 种）**：`neutral`、`accent`、`success`、`warning`、`danger`。
- **交互动作 `ActionItem`**：至少提供 `value`（回传为下一次调用的 `ctx.input`）、`copy`（一键复制到剪贴板，最大 64 KiB）或 `browse`（进入下一级虚拟目录，追加至 `ctx.browse`）之一；可配置 `primary`、`danger`、`confirm`。

## 4. 后台任务机制（`background` 与 `ctx.jobs`）

耗时的批量校验、递归统计或重复文件扫描应进入宿主异步任务队列，避免阻塞前台请求：

1. **三种进入后台队列的方式（取逻辑或）**：
   - 清单静态声明：在 `action` 上设置 `"background": true`。
   - 按文件大小阈值自动入队：在 `action` 上设置 `"threshold": 8388608`（单位字节，任意选中项 `size >= threshold` 即入队）。
   - 动态钩子判断：导出 `background(ctx): boolean`，在执行前（2 秒超时）根据选中数量、是否含目录或总大小决定是否入队。
2. **进度上报与取消协作**：
   - `ctx.jobs.report(percent, label)`：上报 `0..100` 进度与当前状态文本（最多 512 字节）；前台直接执行时可安全调用（宿主自动忽略）。
   - `ctx.jobs.cancelled()`：检查用户是否已取消任务、停用/卸载插件或任务超时，循环中应定期检查并尽快退出。
3. **安全与结果约束**：
   - 携带显式 `ctx.input` 的调用不允许入队（避免将密码或用户输入写入任务历史）。
   - 后台任务结果 JSON 不得超过 256 KiB，且不能返回 `prompt` / `password` 交互（完整结果可安全返回 `list` / `detail` / `grid`）。
   - 任务入队时会锁定每个选中项的 `version`，若执行前文件变更或插件升级，任务将安全中止并提示重新选择。

```ts
export function background(ctx: Files.Context): boolean {
  return ctx.items.length > 1 || (ctx.items.length === 1 && ctx.items[0].size > 8 * 1024 * 1024);
}

export function run(ctx: Files.Context): Files.Result {
  const items: Files.ListItem[] = [];
  for (let i = 0; i < ctx.items.length; i++) {
    if (ctx.jobs.cancelled()) break;
    ctx.jobs.report(Math.floor((100 * i) / ctx.items.length), ctx.items[i].name);
    const hash = ctx.files.hash(i);
    items.push({ title: ctx.items[i].name, subtitle: hash, icon: 'check', action: { label: '复制', copy: hash } });
  }
  ctx.jobs.report(100, '完成');
  return ctx.ui.list({ title: '校验结果', items });
}
```

## 持久化与运行时预算

Go 负责事务、账号隔离、加密、TTL 与数据库迁移，插件只读写 JSON。卸载默认保留数据并锁定原来源，换源前可在「已安装」中显式清除。

| 接口 | 用途与约束 |
| --- | --- |
| `ctx.store.get/set/delete/keys` | 持久偏好，每插件最多 64 键，缺失返回 `null` |
| `ctx.store.batch(changes)` | 单事务原子写入/删除 1–64 项，任一失败整体回滚 |
| `ctx.store.compareAndSet(key, expected, value)` | 比较 JSON 后原子替换，返回是否成功 |
| `ctx.collections.get/set/delete/list` | 集合记录，跨集合共 1024 项，按 UTF-8 字节序分页（`limit` 默认 50，最大 100） |
| `ctx.cache.get/set/delete` | 最多 64 条，`set(key, value, seconds)` 有效期 1–86400 秒 |
| `ctx.secrets.get/set/delete` | 最多 64 条加密机密，需 `"secrets"` 权限与 `FILES_MASTER_KEY` |

- 每条 JSON 值最大 16 KiB；单次调用运行时内存上限 **32 MiB**，最多 **512 次**宿主回调，所有回调累计传输预算 **16 MiB**。
- 文件接口只接受 `ctx.items` 索引（最多选中 128 项）。`files.text` 上限 1 MiB UTF-8；`exec`（通过 `{fd}` / `{file}` 只读传递选中项与 `stateDir` 隔离目录）与 `network`（仅限 HTTPS 或本机回环 HTTP）需在清单声明并经管理员安装确认授权。
- 官方参考实现：[SHA-256 校验](apps/checksum/)（后台任务 + 列表详情）、[重复文件查找](apps/duplicates/)（分组列表 + 空状态）、[文件备注](apps/file-notes/)（表单 + 事件 + 独立页面）、[文件活动](apps/inspector/)（设置校验 + 事件 + 页面）、[EPUB 阅读器](apps/ebook/)（预览 + 进度条详情）、[SMB 共享](apps/smb/)（远程存储提供方）。[宿主服务接口](../docs/extension-runtime.md#operator-managed-services) 默认关闭，由运维按需绑定。

## 发布与更新

### 方式一：Raycast 风格扩展仓库（推荐，零手工哈希）

```text
extensions/
  my-plugin/
    manifest.json   # id、name、version、description、permissions、fields、actions
    index.ts        # 纯 TypeScript / JavaScript 实现
```

1. 在「插件 → 来源」添加 `owner/repo` 或 `https://git.example.com/owner/repo`（自建站点需在 `FILES_PLUGIN_ORIGINS` 中配置 origin 或设为 `*`）。
2. Files 通过 GitHub / Gitea API 自动发现 `extensions/*/manifest.json` 与入口脚本，计算并锁定 SHA-256。
3. 升级只需递增 `version` 并推送，用户在市场点击「检查更新」即可热更新。
4. 本地开发设置 `FILES_PLUGIN_DEV=/path/to/repo`，市场会自动显示「本地开发目录」源，修改后直接刷新重装即可。

### 方式二：集中式 `catalog.json` 目录（官方目录沿用）

1. 保持 `id` 稳定，递增三段版本号（如 `1.1.0`），新建脚本文件并保留历史版本文件。
2. 更新 `catalog.json` 中的 `version`、`file`、`sha256`（`sha256sum` 计算）与 `permissions`。
3. 运行 `make check-plugins && go vet ./... && go test -race -count=1 ./plugins/...` 校验类型、摘要、编译与行为测试。
