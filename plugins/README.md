# Files 插件开发

[官方目录](catalog.json) · [SDK v1 类型](sdk/files.d.ts) · [运行时契约](../docs/extension-runtime.md) · [示例插件](apps/)

Files 只内置本地文件系统。管理员打开插件市场时，宿主先显示最近一次成功获取的目录，再从 GitHub 读取 [catalog.json](https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/catalog.json)。检查更新只获取 JSON。确认安装或更新后，宿主才会下载所选脚本、核对 SHA-256、检查导出函数，并在事务中保存。无需重启应用。断网时已安装的插件仍可加载，访问远程服务仍需网络。

## 写第一个插件

一个版本对应一个 UTF-8 的 JavaScript 或可擦除类型的 TypeScript ES 模块，最大 256 KiB。运行环境是 Go 内的 [MoeJS](https://github.com/MoeForge/moejs)。每次调用使用新环境。钩子按同步函数编写，依赖由宿主注入，无需 npm、Node、DOM、动态导入或外部脚本。

将下面的文件放到自己仓库的 `plugins/apps/counter/1.0.0.ts`。编辑器可以加载 [files.d.ts](sdk/files.d.ts) 获取上下文和结果类型。

```ts
export function run(ctx: Files.Context): Files.Result {
  for (let attempt = 0; attempt < 3; attempt++) {
    const old = ctx.store.get<number>('count');
    const count = (old ?? 0) + 1;
    if (ctx.store.compareAndSet('count', old, count)) {
      return ctx.ui.message('运行了 ' + count + ' 次', '计数器');
    }
  }
  return ctx.ui.message('记录刚刚发生变化，请重试');
}
```

运行 `sha256sum plugins/apps/counter/1.0.0.ts`，将下方占位符替换成 64 位小写十六进制摘要，保存为 `plugins/catalog.json`。

```json
{
  "schema": 2,
  "plugins": [
    {
      "api": 1,
      "id": "counter",
      "name": "计数器",
      "description": "每次点击都会保存新的计数",
      "version": "1.0.0",
      "file": "apps/counter/1.0.0.ts",
      "sha256": "REPLACE_WITH_SHA256",
      "permissions": ["store"],
      "actions": [
        { "id": "count", "label": "记一次", "kind": "background", "slots": ["toolbar", "background"] }
      ]
    }
  ]
}
```

将目录和脚本推送到 GitHub 的 `main`。在「插件 → 来源」添加 `owner/repo`，在市场里点击「安装」，核对来源、版本、摘要与权限后选择「下载并安装」。回到本地文件，使用工具栏或空白处菜单运行。不同账号拥有各自的计数。

## 持久化

Go 负责事务、隔离、加密、有效期和数据库迁移。插件只读写 JSON。每个安装账号和插件 ID 对应独立命名空间。更新、停用和重启保留数据。卸载默认保留数据并绑定原来源，换源前可在「已安装」永久清除。新版本需要自行兼容旧记录，适合在值里放业务版本号。

| 接口 | 用途与约束 |
| --- | --- |
| `ctx.store.get/set/delete/keys` | 持久偏好，每插件 64 个键。缺失返回 `null` |
| `ctx.store.batch(changes)` | 一次事务内按顺序写入或删除 1–64 项，任一失败整体回滚 |
| `ctx.store.compareAndSet(key, expected, value)` | 比较 JSON 后原子替换，返回是否成功。期望值 `null` 同时匹配缺失键与 JSON null |
| `ctx.collections.get/set/delete/list` | 按集合保存记录，跨集合共 1024 项。列表元素为 `{key,value}` |
| `ctx.cache.get/set/delete` | 最多 64 条，`set(key,value,seconds)` 有效期 1–86400 秒。过期即不可见 |
| `ctx.secrets.get/set/delete` | 最多 64 条，需要 `secrets` 和运维配置的 `FILES_MASTER_KEY`。仅用于该插件自己的机密值 |

每条 JSON 值最多 16 KiB，键为 1–128 字节的安全名称，不能含路径分隔符、控制字符或使用 `.`、`..`。集合名以小写字母开头，仅含小写字母、数字、下划线和连字符。分页按 UTF-8 字节排序，`prefix` 是字面前缀，`offset` 默认 0，`limit` 默认 50，最大 100。多次请求间如有写入，分页结果可能移动。

```ts
ctx.store.batch([{ key: 'view', value: 'list' }, { key: 'draft', delete: true }]);
ctx.collections.set('books', 'book-54', { chapter: 3 });
const books = ctx.collections.list<{ chapter: number }>('books', { prefix: 'book-', limit: 20 });
ctx.cache.set('last-count', books.length, 300);
```

## 钩子与界面

| 导出函数 | 触发条件 |
| --- | --- |
| `matches(ctx)` | 可选，判断当前操作是否适用。显示菜单和执行前都会检查 |
| `background(ctx)` | 可选，返回 true 进入后台队列。清单也可声明 `background` 或按字节数设置 `threshold` |
| `run(ctx)` | 处理清单中的 `actions`，用 `ctx.action` 区分操作 |
| `match(ctx)`、`onOpen(ctx)` | `preview` 扩展名匹配后可再判断是否接管，打开失败会尝试其他预览方式 |
| `onBeforeClose(ctx)`、`onClose(ctx)` | 正常关闭时可返回 `{preventClose:true,text:'…'}`，关闭通知尽力送达，进度应及时保存 |
| `settings(ctx)`、`page(ctx)` | 校验表单的非密码配置，或渲染清单中声明的独立页面 |
| `list(ctx)`、`read(ctx)` | 远程位置调用宿主传输接口。连接配置来自 `fields`，密码由宿主单独处理 |
| `onEvent(ctx)` | 按 `events` 订阅 created、updated、moved、trashed、restored、jobCompleted、jobFailed。事件是通知，不适合用作审计凭证 |

操作槽位有 `menu`、`selection`、`background`、`toolbar`、`inspector`、`preview`、`result`、`settings` 和 `page`。配置 `kind`、`multiple` 和 `extensions` 控制选择范围。任务结果只对仍与原版本匹配的输入提供后续操作。

### 宿主受控 UI 组件库（Raycast 风格）

插件不允许输出 HTML、CSS 或任意脚本，必须使用宿主提供的严格类型化 UI 组件库，由 Go 校验枚举与边界并由 SolidJS 统一渲染：

| 组件接口 | 用途 |
| --- | --- |
| `ctx.ui.list(spec)` | 可搜索列表，支持分组（`sections`）、语义图标（固定 14 种枚举）、彩色标签（`tags`）、右侧分栏详情（`detail`）与键盘上下键/回车触发 `action` |
| `ctx.ui.detail(spec)` | 结构化详情页，支持键/值元数据（可一键复制）、标签、宿主原生进度条（`progress: 0..100`）、正文/代码块（`code: true`）与底部操作栏（支持二次确认 `confirm`） |
| `ctx.ui.form(spec)` | 多字段受控表单（`text`、`password`、`textarea`、`number`、`checkbox`、`select`），支持预填默认值（`defaultValue`），提交时序列化为 JSON 传入 `ctx.input` |
| `ctx.ui.grid(spec)` | 2–4 列指标/卡片网格，支持图标、数值、进度条、标签与搜索筛选 |
| `ctx.ui.toast(title, tone?)` | 触发宿主顶部通知条（亦可在任意视图中通过 `toast` 字段附带） |
| `ctx.ui.message` / `table` / `prompt` / `copy` | 轻量结果视图，继续完全兼容 |

`ctx.user`、`ctx.locale`、`ctx.directory`、`ctx.items`、`ctx.target`、`ctx.profile`、`ctx.browse`、`ctx.input`、`ctx.event` 和 `ctx.plugin` 提供当前上下文。文件操作只接受 `ctx.items` 中的索引，最多选 128 项。宿主重查权限和版本。`files.metadata` 允许统计，`files.read` 还允许读取不超过 1 MiB 的 UTF-8 文本、哈希、目录、归档目录和 EPUB 章节。使用 `ctx.jobs.report` 报进度。显式输入不会随任务入队，避免将口令写入历史。单次调用的运行时内存预算 32 MiB，最多 512 次宿主回调，所有回调累计传输预算 8 MiB。

[SMB](apps/smb/) 示范多连接与侧栏，[EPUB](apps/ebook/) 示范预览与阅读进度，[文件活动](apps/inspector/) 示范页面、设置和事件，[校验](apps/checksum/) 示范后台任务。[宿主服务接口](../docs/extension-runtime.md#operator-managed-services) 默认关闭，只能由运维单独配置。

## 发布和更新

支持两种分发方式，无需为插件打包压缩包或编译额外二进制：

### 方式一：Raycast 风格扩展仓库（推荐，零手工哈希）

在 GitHub 或自建 Gitea 仓库的 `extensions/` 下，每个插件一个独立目录，包含 `manifest.json` 和入口脚本（默认 `index.ts`）：

```text
extensions/
  my-plugin/
    manifest.json   # id、name、version、description、permissions、fields、actions
    index.ts        # 纯 TypeScript / JavaScript 实现
```

1. 管理员在「插件 → 来源」直接添加 `owner/repo` 或 `https://git.example.com/owner/repo`（自建站点需在 `FILES_PLUGIN_ORIGINS` 中列出 origin，或设为 `*` 信任管理员添加的任意 HTTPS 仓库）。
2. Files 通过 GitHub / Gitea API 自动发现 `extensions/*/manifest.json`、读取入口脚本并自动计算 SHA-256，在安装确认时锁定摘要。
3. 升级只需修改脚本、递增 `manifest.json` 的 `version` 并推送仓库，用户在 Files 点击「检查更新」即可热更新，无需重启服务。
4. 本地开发时可设置 `FILES_PLUGIN_DEV=/path/to/repo`，市场会自动显示「本地开发目录」源，修改源码后直接刷新重新安装即可调试。

权限中的 `exec`（执行本机 PATH 中的 CLI，支持只读传入选中文件 `{fd}` / `{file}` 与隔离状态目录 `stateDir`）与 `network`（访问 HTTPS 或本机回环 HTTP 接口）需在清单声明，并由管理员在安装确认弹窗中显式授权后生效。

### 方式二：集中式 `catalog.json` 目录（官方目录沿用）

1. 保持 ID 稳定，使用递增的三段数字版本，例如 `1.0.1`。新建相应脚本文件，保留已发布版本。
2. 更新目录中的 `file`、`version`、`sha256` 和所需权限。路径必须相对目录，不能跨源。一个目录最多 128 项、512 KiB。
3. 在 Files 源码仓库执行 `make check-plugins` 和 `go test ./plugins/...`。目录测试会校验全部摘要、编译脚本并检查导出函数。
4. 先发布脚本或与目录在同一提交发布。用户打开市场或点「检查更新」后，确认具体版本才会下载。GitHub 缓存可能使新目录稍晚出现。失败时已安装版继续可用，停用状态也会保留。

私有源可在目录刷新和安装时分别输入只读令牌，令牌不保存，不跟随重定向。摘要用于检测内容变化，来源的发布者仍须可信。
