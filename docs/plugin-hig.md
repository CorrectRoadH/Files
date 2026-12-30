# Files 插件人机界面与开发设计指南

[快速上手与 API 速查](../plugins/README.md) · [SDK v1 类型](../plugins/sdk/files.d.ts) · [运行时架构](extension-runtime.md) · [官方插件](../plugins/apps/)

先从用户正在处理的文件、目录或连接出发，再决定入口、交互和权限。本文用「应」描述设计要求，用「宿主校验」描述当前运行时强制执行的规则。

## Part I · 基础原则（Foundations）

1. **上下文优先（Context First）**。在用户准备行动的位置提供能力。文件工具沿用选区，连接管理集中在设置，只有跨目录的独立工作流才进入工作区。
2. **原生一致（Native Consistency）**。沿用宿主结构化视图、内置图标、文件类型徽章和快捷键体系。标题说明对象，内容呈现结果，操作紧贴作用对象。
3. **最小权限与可预期（Least Privilege & Predictability）**。按实际使用声明权限。破坏性操作先给预览或明确确认，耗时工作提供进度和取消，部分成功时说明已完成和待处理的范围。
4. **零外部依赖优先（Self-Contained by Default）**。默认用单文件 TypeScript 和宿主 SDK。确有网络服务或外部工具依赖时，提前说明用途、不可用时的表现和恢复方法。已安装的脚本可在离线时加载，仍应验证插件自身的离线功能。

## Part II · 界面与交互（Interface & Interaction Patterns）

### 选择入口

从第一个适用的问题开始。插件可以组合贡献类型，每个入口都应服务于一个清晰的用户意图。

| 如果用户要… | 采用（Do） | 避免（Don't） |
| --- | --- | --- |
| **添加并反复访问网络位置** | 用 `provider: true` 和恰好一项对应的 `storage.smb`、`storage.webdav` 或 `storage.s3`。让用户在设置管理连接，在「位置」浏览。导出 `list` 和 `read`，交由宿主流式读取与传输。见 [SMB](../plugins/apps/smb/index.ts)。 | 用文件动作模拟挂载点，或为普通连接自建密码保存方式。 |
| **挂载现有文件容器或创建卷** | 用 `provider: true` 和 `storage.vault`。沿用宿主的新建、打开、挂载和锁定入口。已挂载的卷随生命周期出现在「位置」。见 [VeraCrypt](../plugins/apps/veracrypt/index.ts)。 | 增加空白设置页或长期显示未挂载的临时卷。 |
| **对当前选区或目录执行操作** | 用 `actions`。单文件优先 `menu`，多选用 `selection`，详情辅助信息用 `inspector`，目录空白处操作用 `background` 槽位。快速查询直接展示结果，长操作经任务中心。见 [空间分析](../plugins/apps/disk-usage/index.ts)和[批量重命名](../plugins/apps/batch-rename/index.ts)。 | 为一次性操作占用「位置」或加空设置页。 |
| **消费某类文件的内容** | 声明 `preview` 和 `onOpen(ctx)`。缩略图单独用 `thumbnails` 和 `onThumbnail(ctx)`，类型标识用 `fileTypes`。保留宿主「打开方式」选择。见 [漫画预览](../plugins/apps/comic/index.ts)。 | 为预览器单设侧栏入口，或在生成缩略图时读取整本内容。 |
| **跨目录持续浏览或管理一组记录** | 声明 `page` 并导出 `page(ctx)`，进入「工作区」。如果记录跟踪文件，按需声明 `events` 权限及订阅，借 `onEvent(ctx)` 处理移动、回收和恢复。见 [文件备注](../plugins/apps/file-notes/index.ts)。 | 把工作区记录做成挂载位置，或只在文件第一次打开时关联路径。 |

声明 `action.kind`、`multiple`、`extensions` 和 `localities` 做快筛。宿主先检查这些条件，再调用可选的 `matches(ctx)`。探测钩子应便宜、无副作用，也应允许空选区动作通过适用性检查。[宿主匹配与调用](../extensions.go)

### 选择视图

| 原语 | 适合 | 避免 |
| --- | --- | --- |
| `detail` | 单对象摘要、检查报告或短日志。标题标对象，副标题交代范围或结果，`metadata` 放可扫读的字段，`body` 补充说明。 | 用拼接文本模拟表单、分栏或富媒体。 |
| `list` | 可搜索记录、逐项结果和变更预览。以 `sections` 分组，使用 `empty` 解释无记录的原因及下一步。需要深看某一条时给该行 `detail`。 | 给每行重复添加多个全局操作，或无界返回结果。 |
| `form` | 多字段输入和需要解释的选项。用可见 `label`、`hint` 与明确的 `submitLabel`。提交值以 JSON 字符串进入 `ctx.input`。 | 把 placeholder 当标签，或预填密码。 |
| `grid` | 可并列比较的独立指标或卡片，`columns` 可设为 2–4。 | 把长文本、逐项核对或严格顺序的步骤排成卡片。 |
| `media` | 宿主管理的图片和漫画预览，或使用宿主媒体地址的视频、音频。按需返回 `src` 或 `slides`。使用宿主的 `/api/media/` 地址或 PNG、JPEG、WebP、GIF 的 Base64 图片 data URL，并为页序与图注提供语义。 | 把任意网页、远程 URL 或附件 HTML 当作媒体内容。 |
| `toast` | 简短反馈，例如「已保存备注」。用 `success` 表示已经完成，用 `warning` 表示需要留意的结果。 | 把确认、长错误或唯一可见的任务结果放进通知。 |
| `prompt` | 一个简短问题、单个输入或简单选择。口令输入用第二个参数 `true`。 | 用多次弹问收集相互依赖的字段。 |

一个视图通常只高亮一个 `primary` 操作。用具体动词描述结果，例如「复制校验值」「预览重命名」。破坏性按钮设 `danger: true` 并写 `confirm`，说明对象、数量和不可逆后果。避免在同一按钮设置 `primary` 和 `danger`，通用按钮栏优先渲染 `primary`。行内破坏性操作采用能显示危险样式的 `actions` 按钮或移到详情按钮栏。宿主确认只负责交互，执行端仍需检查权限、选区和确认状态。[SDK 类型](../plugins/sdk/files.d.ts) · [界面渲染](../web/PluginUI.tsx)

图标取自对应的白名单，清单 `icon` 与视图 `IconName` 使用各自的集合。状态标签用 `neutral`、`accent`、`success`、`warning`、`danger`。文件类型图标使用 `fileTypes` 的十色徽章 `blue`、`indigo`、`purple`、`orange`、`amber`、`green`、`teal`、`red`、`pink`、`slate`，徽章 `label` 最多 6 个 UTF-8 字节。颜色与图标都应有可读的状态名称。[清单校验](../plugins/catalog.go) · [视图校验](../plugins/ui_validate.go)

### 多步流程与确认

每次点击都是一次新调用。用 `ctx.action` 分派入口，用 `ctx.input` 承接表单或按钮回传。按钮的 `ActionItem.value` 可约定为 `step:arg`，例如 `confirm:17`。只拆第一个冒号，白名单校验步骤，并按步骤校验后缀。表单原生回传 JSON，识别当前阶段后再解析，逐项校验运行时类型。输入为空时只展示初始界面。未知步骤、重复提交和过期状态都应给出恢复路径。

- **共有步骤先分派。** `settings` 与 `command` 使用 `kind: "background"` 时没有选中文件。设置页与文件动作共用设备授权时，先分派 `login`、`check` 等公共步骤，再在文件分支要求 `ctx.items.length > 0`。若实现了 `matches`，也按 `ctx.action` 区分空选区入口，避免它在进入 `run` 前拦截流程。
- **把待确认数据留在服务端。** 在 `ctx.store` 中保存有失效时间的 `pending` 记录，回传值只带短期查找令牌。记录应绑定动作、位置和目录，涉及文件时绑定选区路径及可用的版本。命中记录本身不能作为授权。确认时重新验证作用范围、权限、冲突和有效期，用 `ctx.store.compareAndSet` 原子地把记录标记为已确认，拒绝重复或跨上下文提交。用固定槽位或有界键数管理记录，清理过期项。
- **按阶段保留正确的数据。** 设备授权的敏感凭据进入 `secrets`，普通状态可进有界记录。批量操作先展示新旧值、跳过项和冲突。确认后需要入队时只传无敏感信息的引用，后台再验证计划并处理重试。执行中可分批提交时，展示部分成功及其影响。

`kind: "background"` 仅匹配空选区。把它和自动入队字段 `background: true` 分开考虑。需交互确认的动作保持初次和后续交互在前台，确认完成才返回 `ctx.jobs.enqueue(input, label?)`。如果自动入队条件成立，宿主会拒绝同时带非空 `input` 的前台调用。批量重命名可作为预览与确认的视觉参考。[调用与入队](../extensions.go) · [批量重命名](../plugins/apps/batch-rename/index.ts)

### 加载、进度、完成与取消

即看即关的查询目标是两秒内返回，用宿主弹窗的加载态承接。两秒是体验目标，插件前台调用的实际超时按钩子和权限决定。对无需交互的长操作，用清单 `background: true`、以所选任一项目大小（字节）计算的 `threshold`，或 `background(ctx): boolean` 动态选路。三个自动条件取或。交互完成后可从前台 `run` 或 `page` **返回** `ctx.jobs.enqueue(input, label?)`，其中 `input` 是非空且最多 8192 字节的字符串，后台执行不能再次入队。

在每个有界工作单元开始前检查 `ctx.jobs.cancelled()`，在批次或阶段切换时调用 `ctx.jobs.report(percent, label)`。百分比为 0–100 的整数，说明最多 512 字节。按工作量节流，长文件或慢网络也要有反馈，报告频率需留在宿主回调预算内。任务只有真正完成才报告 100%。将重试视为重新执行，继续前先核对已有输出，防止重复写入。任务请求会持久化，进度、标题和入队参数都应去除凭据及令牌。[调用与入队](../extensions.go) · [进度校验](../plugin_bridge.go) · [任务持久化](../jobs.go)

### 全视口媒体和文档

`detail.body` 用于文本摘要、日志和元信息。图文混排、漫画和电子书需要宿主持有预览区域、导航、滚动与缩放，插件返回目标版本支持的结构化结果。漫画用 `media`，较长内容按页或小批次呈现，避免一次回传整册。电子书发布前验证目标 Files 版本的专用阅读器及其 SDK 契约。缺少富文档能力的版本可以保留可用的「打开方式」，并说明预览限制。文字提取结果为空时，图像封面和图文页仍可能有效，应按原内容显示，避免将其标为「暂无正文内容」。[漫画预览](../plugins/apps/comic/index.ts) · [媒体校验](../plugins/ui_validate.go)

### 文案、国际化与无障碍

清单默认中文，并在 `i18n.en` 覆盖名称、简介、页面名、字段和动作。字段和动作键必须来自基础清单。`submenus` 的条目数与对应基础子菜单相同。运行时用 `ctx.locale` 选择整句翻译，覆盖空态、确认、错误、按钮和任务进度。中英文动词与对象要保持一致，避免把多个片段拼成固定语序。

告诉用户发生了什么以及如何继续，例如「连接凭据已失效。请在设置中重新连接 SMB 共享。」对无数据、无匹配、无权限、取消和部分失败提供不同反馈。预期的可恢复错误在视图或通知里给出下一步，避免把原始堆栈、上游响应体或凭据显示给用户。由调用接口转交 `pluginFailure` 的错误中，无权限为 403，版本或来源过期为 409，取消或超时为 408，非法数据键等执行校验失败为 422。来源不可用、配额不足和主密钥问题也返回 422，界面应根据已知原因说明如何处理。[HTTP 错误映射](../server.go) · [状态码](../internal/httpx/httpx.go)

用宿主原语保留键盘操作和布局适配。文本标签要脱离颜色也能理解，字段应有明确可见名称，图片页应有能说明内容或页序的标题或图注。用键盘实测打开、提交、返回和关闭，并在深浅色主题与窄屏验证内容和操作是否可达。

### 快捷键

`action.hotkey` 使用 TanStack Hotkeys 单键组合，至少含一个主修饰键，例如 `Mod+Shift+R`。宿主接受 `Mod`、`CommandOrControl`、`Control` / `Ctrl`、`Alt` / `Option`、`Meta` / `Command` / `Cmd`，可加 `Shift`。避免占用宿主搜索、剪贴板或文件操作快捷键，在 macOS 与 Windows/Linux 验证显示和冲突，保留自然的菜单入口供解绑后的用户使用。[快捷键校验](../plugins/catalog.go)

## Part III · 工程与代码风格（Engineering & Code Style）

### 目录与分发

推荐使用 `extensions/<id>/manifest.json` 与同目录 `index.ts`，需要改入口时声明 `entry`。可公开读取的仓库可以免令牌。私有仓库为来源刷新和安装或更新提供访问令牌，令牌为请求用凭据，宿主不会保存。自建来源需要环境允许对应 origin。集中式目录使用 `catalog.json`，按 [发布速查](../plugins/README.md#9-本地调试发布与安装)更新 `file` 和 `sha256`。

每次发布递增 `version`，用三段数字表达兼容性变化并保持 `id` 稳定。「检查更新」刷新来源后以清单与脚本摘要等组成的安装 `revision` 判断变化，也能提示修复损坏的同修订版。单独改变版本号会改变 `revision`，修改脚本时也必须让来源解析到新摘要。注意妥善处理重装与更新后仍保留的数据。[目录及修订标识](../plugins/catalog.go) · [安装与更新状态](../plugins/manager.go)

### 选对存储容器

配额按账号和插件隔离。每条写入的 JSON 值最多 **16 KiB**，包括 JSON 编码开销。

| 容器与权限 | 适合 | 上限 |
| --- | --- | --- |
| `store` | 小型设置状态、游标、短期待确认记录。批量更新用 `batch`，并发状态变更用 `compareAndSet`。 | 64 键，单次 `batch` 1–64 项。短期记录的过期由插件检查。 |
| `collections` | 多条独立记录，如文件备注。集合名匹配 `^[a-z][a-z0-9_-]{0,63}$`。 | 跨所有集合共 1024 项。列表默认 50，每页最多 100 项，按 UTF-8 字节序。 |
| `cache` | 可重新计算的结果和派生信息，失效后可以回源。 | 64 条，TTL 为 1–86400 秒。 |
| `secrets` | 令牌、密码等敏感凭据。宿主基于 `FILES_MASTER_KEY` 使用 AES-GCM 加密，绑定账号、插件、容器和键。 | 64 条，每条同样受 JSON 的 16 KiB 上限约束。 |

`store`、`cache`、`secrets` 和集合记录的键都必须是合法的 UTF-8 单段名。存储层调用 `plugins.Segment(key)` 并额外限制 **128 字节**。键非空，不能等于 `.` 或 `..`，不得包含斜杠、反斜杠或控制字符。直接把 URL 拼成 `token:https://example.com` 会触发 422。优先使用稳定的连接 ID。确需从外部文本取键，可先用 `replace(/[^a-zA-Z0-9._-]+/g, '_')` 生成 ASCII 片段，再加用途前缀并验证长度、避免清洗或截断后发生碰撞。键本身使用非敏感标识。[数据校验](../plugins/data.go) · [单段名规则](../plugins/provider.go)

连接设置的密码字段由宿主保管，`ctx.profile` 只包含非密码字段。业务凭据放入 `secrets`，并让服务端配置有效的 `FILES_MASTER_KEY`。在缺少主密钥、凭据失效或网络不可用时给出恢复路径。避免把凭据写进 `store`、`collections`、`cache`、日志、任务请求、结果视图或剪贴板。

### 感知存储位置

第一层用 `action.localities` 声明允许的位置，缺省仅 `local`。第二层在 `matches`、`match` 或实际执行前检查 `ctx.location.capabilities` 和对象状态。预览钩子使用 `match` 细筛，不使用动作的 `localities`。

| 当前位置 | 应检查的行为 |
| --- | --- |
| 本地 `local` | 宿主提供 `localFD` 与 `randomRead`。文件 SDK 使用当前目录或已选项目索引，写操作还需要 `files.write`、`write` 能力及宿主授权。 |
| SMB / WebDAV / S3 `remote` | 慢速位置。当前 S3 提供 `randomRead`，SMB / WebDAV 未通过此上下文标记它。三者均无 `localFD`，网络文件路径不能作为本机路径。 |
| VeraCrypt 挂载卷 `virtual` | 快速位置，有 `randomRead`，无 `localFD`。卷内文件与用于挂载的本地容器文件处于不同位置。 |

`randomRead` 是位置能力提示，文件 SDK 的桥接仍要求 `localFD`，按选区读取不能靠扩大 `localities` 获得。对不支持的位置隐藏不适用动作，或者明确告知用户可先复制到本地再运行。[位置能力与匹配](../extensions.go) · [文件桥接](../plugin_bridge.go)

### 编写可重入的 TypeScript

入口为单个有效 UTF-8 的 JavaScript 或可擦除类型的 TypeScript ES 模块，最多 **256 KiB**。MoeJS 同步调用导出钩子，每次创建独立 realm。模块级常量适合放翻译与规则，跨调用状态需要显式存储。使用 `Files.Context`、`Files.Result` 和具体字段类型约束钩子。插件无须 Node、DOM、动态代码或打包依赖。

把输入当作未验证数据。用 `try/catch` 处理 JSON 解析，验证对象形状、字符串长度、枚举、数值范围和文件名。选择范围窄且耗时有界的正则，对大输入分批处理。网络请求显式设置合理的 `timeoutSec`，检查 HTTP 状态并把错误转换成可操作的提示。确需 `network`、`exec` 或 `services` 时说明原因和依赖，按 SDK 的钩子限制使用。外部服务选择的文件、参数和目标都应经过校验。

每次调用内存上限 64 MiB，最多 512 次宿主回调，回调传输预算 24 MiB，声明 `files.write` 时为 48 MiB。按 UI 与文件 SDK 的单项上限分页、分批。前台能完成的小查询保持简单，写操作尽量幂等，只在写入成功后刷新当前列表。[运行时权限和预算](../plugins/runtime.go)

在仓库根目录运行以下命令，用 TypeScript 对照 SDK 校验官方批量重命名脚本。

```bash
tsc --strict --target ES2022 --module ESNext --skipLibCheck --noEmit \
  plugins/sdk/files.d.ts plugins/apps/batch-rename/index.ts
```

## Part IV · 反模式与发布评审（Anti-Patterns & Review Checklist）

| 反模式 | 改法 |
| --- | --- |
| 完整 URL 进入 secret key，调用返回 422 | 用合法、短小、无碰撞的连接标识。 |
| 空选区的设置页动作报「请选择文件」或反复回到登录 | 在选区门禁之前处理公共步骤，同时检查 `matches` 的分支。 |
| 交互中途触发自动入队，携带 `input` 被拒绝 | 保持整个确认过程在前台，确认后显式返回 `enqueue` 结果。 |
| 富媒体转成 `detail.body` 后封面消失 | 走宿主结构化阅读视图，单独验证纯图像页。 |
| 快速统计占满任务中心 | 在当前上下文显示加载与统计结果。 |
| 进度停滞，取消之后仍显示成功 | 逐批报告可解释的进度，检查取消并停在安全边界。 |
| 模块级可变变量保存登录状态或阅读进度 | 选择对应的宿主持久化容器，每次调用重新读取。 |
| 预览确认值含完整写入计划或密码 | 只传不含敏感信息的引用，执行端重验记录、权限与目标。 |
| 把所有位置当本地盘 | 声明 `localities` 并检查 `localFD`、`randomRead`、`write`。 |
| 只用红色表示危险，按钮写「确定」 | 使用描述后果的按钮文本与确认提示。 |
| 裸抛 SDK 异常，用户只收到泛化的 422 | 在可恢复分支提供经过整理的原因与下一步。 |
| 漏掉 `i18n.en`，或添加非法市场标签 | 校验翻译 ID 与菜单路径，从官方白名单选择标签。 |
| 清单声明了能力，脚本缺少对应导出 | 按清单速查逐项核对，从真实入口安装并触发。 |
| 提升操作权限来回避数据或位置错误 | 修正调用与作用域，按实际需要申请权限。 |

### Plugin Release Checklist

- [ ] 入口与用户意图匹配，`id`、名称、简介、官方标签、图标与清单字段通过校验，导出齐全。
- [ ] 权限与位置范围最小，远程和虚拟卷按支持能力显隐，离线或缺依赖时有恢复提示。
- [ ] 键名、JSON 值、分页和 TTL 符合配额，敏感数据进入 `secrets`，结果、任务信息和日志无凭据。
- [ ] 破坏性操作经过预览或确认，服务端重验状态。覆盖重复确认、过期、文件变更和部分成功。
- [ ] 中英文标题、确认、错误和进度一致，键盘、窄屏与深浅色可用，空态给出可执行的下一步。
- [ ] 媒体预览保留图文内容，在目标版本实测封面、翻页与关闭；任务实测进度、取消与重试。
- [ ] 通过 `tsc --strict --target ES2022 --module ESNext --skipLibCheck --noEmit`，使用 `FILES_PLUGIN_DEV` 从插件市场加载，并通过实际操作入口验证主要流程与错误分支。
- [ ] 发布递增 `version`，集中目录同步 `sha256`，从实际分发来源实测检查更新、安装与旧数据续用。

## 多步操作、路径选择和定时任务

- 用 `ctx.session` 保存当前向导的步骤和临时输入。用 `{ label: '返回上一步', back: true }` 恢复之前的界面。返回时宿主不会重跑钩子，插件需要的撤销操作可通过独立动作完成。
- 用 `ctx.ui.pickPath` 统一选择本地文件和目录。标题和提交按钮应说明用途，例如「选择导出目录」「使用此目录」。宿主通过相同钩子的 `ctx.pickedPaths` 传递经过验证的选项，原始选择仍在 `ctx.items`。
- 用 `ctx.ui.custom` 实现需要直接操作图表、表格或模型的界面。用标题标识视图、用声明式 actions 提供键盘可访问的操作。从 `files:data` 接收当前视图需要的 JSON。页面代码运行在不透明源沙箱内，宿主转发的动作限于声明的 action 值。传入视图的所有数据均应适合向操作者显示。
- 用 `schedules` 声明周期任务。名称应描述会执行的动作，描述应具体说明范围及可能写入的位置。每个安装版本默认关闭。管理员可用五段 UTC cron 配置并分别试跑、保存或关闭任务。

```ts
export function run(ctx: Files.Context) {
  if (ctx.pickedPaths) {
    return ctx.ui.detail({
      title: "导出目录",
      body: ctx.pickedPaths[0].join("/") || "/",
      actions: [{ label: "返回上一步", back: true }],
    });
  }
  return ctx.ui.pickPath({
    title: "选择导出目录",
    mode: "directory",
    submitLabel: "使用此目录",
  });
}
```
