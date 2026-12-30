# Files 的运行与数据边界

Files 是独立的 Linux 应用。Go 服务将 SolidJS 的静态构建产物嵌入单个可执行文件。浏览器和 API 共用一个 origin。默认监听 `127.0.0.1:8317`，默认文件目录为 `~/Files`，默认状态文件为 `${XDG_STATE_HOME:-$HOME/.local/state}/files/files.sqlite`。显式指定的文件目录需预先存在，数据库、密钥和状态目录应位于文件目录之外。

## 身份与访问

- 仅本机直连、未设置 `FILES_PUBLIC_URL` 且数据库为空时，允许通过本机浏览器创建首位管理员。对外监听或使用反向代理时，首次启动需设置 `FILES_ADMIN` 和 `FILES_PASSWORD`。初始化成功后移除密码环境变量。
- 账号授权以服务端为准。普通用户被限制在分配的已有子目录中，账号和用户组规则按路径前缀收紧读、下载、写和删除权限。批量操作无法保证逐项授权时直接拒绝。
- 管理、分享管理和插件使用浏览器会话。API 令牌使用 `Authorization: Bearer`，不能调用管理、插件或后台任务接口。浏览器 POST 使用同源校验、`X-Requested-With: XMLHttpRequest` 和 JSON 上传参数，二进制上传使用 `application/octet-stream`。
- 使用 HTTPS 域名或 localhost 注册通行密钥。OIDC 配置项为 `FILES_OIDC_ISSUER`、`FILES_OIDC_CLIENT_ID`、`FILES_OIDC_CLIENT_SECRET`。在身份提供方登记 `FILES_PUBLIC_URL` 加 `/api/account/oidc/callback`。已有账号需要绑定对应的身份。
- 分享链接的令牌在 URL fragment 中，访问请求将令牌或接收记录 ID 放在请求体中。分享按所有者当前权限和文件身份重新校验，可设置接收人、口令、到期时间、下载和目录上传权限。对代理关闭请求体和敏感请求头日志。

## MCP 服务

管理员通过设置页管理服务和专用令牌。`POST /api/mcp/{settings,save,tokens,create-token,revoke-token}` 使用现有浏览器会话与 CSRF 检查。全局设置存入 `files_mcp_settings`，缺省关闭。令牌存入身份模块的 `files_mcp_tokens`，绑定创建者账号，只存摘要，可选择有效期。令牌适用于 `/mcp`，账号状态和 ACL 在每个请求中重新检查。

`/mcp` 在现有进程内提供无状态 Streamable HTTP。Origin 检查使用配置的公开地址和白名单。配置公开地址与 OIDC issuer 后提供 RFC 9728 元数据。客户端使用设置页签发的 Bearer 令牌接入。

工具路径和 `files:///` URI 相对令牌账号根目录，使用斜杠分段。全局允许目录相对 `FILES_ROOT`，取白名单与账号 ACL 的交集。写入和回收独立授权，遵循账号受限模式与现有移动权限。删除复用账号根目录内的回收站。调用日志记录账号、工具、目标路径和结果。禁用服务或撤销令牌对后续请求生效。

## 文件操作

路径使用逐段的字符串数组。宿主通过已打开的目录描述符访问文件，拒绝软链接、特殊文件、穿越路径和保留的 `.files-*` 名称。业务目录应由可信系统用户管理，避免并发外部改写。使用支持 `renameat2(RENAME_NOREPLACE)`、硬链接和匿名临时文件的 Linux 文件系统。跨设备移动会失败。

- 新建、上传、导入、复制、移动、解压和恢复均不覆盖同名项目。编辑已有文档需要匹配版本，外部进程仍可能在最终检查后改写文件。文本上限 4 MiB，最近 30 个历史版本存放在同级 `.files-versions`。已失去文件关联的历史不会自动清理。
- 分块上传单文件最大 16 GiB，前端每次上传 4 MiB，最多同时传 3 个文件。上传会话在当前进程中有效，闲置 6 小时后过期。暂停可续传，关闭上传窗口会取消未完成任务。空目录不随文件夹上传。
- 删除先把原件和元数据一起移到账号根目录下的 `.files-trash`。支持查看、恢复和手动清除。永久删除不可撤销。请将回收站和版本目录随业务文件一并备份。
- 多选复制、移动和回收由后台队列处理，最多 3 项同时执行。取消保留已完成步骤，异常退出后的未完成任务显示为中断，重试前核对文件状态。不会自动重放写操作。
- 后台任务页用 `jobs/list` 的 `summary` 和 `history` 读取当前账号可见的保留记录。列表从已有请求派生当前项的相对路径、目标路径和完成数量，不返回凭据、插件输入或宿主路径。流式复制按当前文件或远程传输的实际字节和耗时估算速度及剩余时间，未知总量时省略估时。清理仅移除确认时已完成的历史记录及其结果，批量重试只对明确选中的任务逐项调用原有接口，保留各项校验及失败反馈。
- 默认不在磁盘写入缓存。可将 `FILES_CACHE_DIR` 设为文件目录外的绝对路径，服务会在其下使用权限为 `0700` 的独立子目录：`thumbnails`（最多 4000 个缩略图、总计 256 MiB）、`search`（后台持久化文件名索引快照，默认上限 200 万条，可通过 `FILES_SEARCH_MAX_ENTRIES` 调整；按目录 `mtime/ctime` 增量对账并随文件操作实时更新，VeraCrypt 加密卷搜索仅在内存中运行且绝不落盘）与 `text-extract`（PDF 正文提取缓存，最多 4000 项、总计 256 MiB）。含符号链接的路径不启用缓存。
- 媒体流支持 Range。PDF 限制 MIME 和文件头，播放解码能力受浏览器影响。缩略图和字幕可用支持 `fd:` 协议的 ffmpeg、ffprobe，PDF 预览图与正文检索需要 Poppler。7z、RAR 和加密 ZIP 需要相应格式受支持的 7zz 或 7z。外部解码器只接收已打开的文件。解压时由 Go 在目标父目录内暂存，完整校验后一次发布。

## 插件

首次安装不包含任何插件。市场的目录和脚本来自运行时网络请求。Go 宿主提供 MoeJS 运行时、声明式 UI、限定权限的服务、稳定的 JSON 数据接口和任务队列。应用构建无需插件目录或脚本。管理员在每个账号下自行确认安装和更新。详见 [插件开发](../plugins/README.md) 和 [宿主接口](extension-runtime.md)。

## 数据库和恢复

SQLite 和 PostgreSQL 共用一套服务端语义。数据库保存账号和权限、API 令牌摘要、通行密钥、分享、偏好、任务历史、插件包、来源及插件数据。文件内容留在业务目录。TOTP、选择记住的远程凭据和插件机密依赖数据库外的 `FILES_MASTER_KEY`，请分开备份。临时会话和未完成上传不能用于灾备恢复。

迁移前停机。使用 [迁移命令](../README.md#切换到-postgresql) 创建新的 SQLite 快照，目标需为空。迁移在 PostgreSQL 事务内锁定目标表，逐条检查字段和总行数，跳过登录会话。迁移后保持相同的文件根目录与主密钥，重新登录。回退时先停止写入，保留迁移后的数据库并核对新增数据，再决定是否切回原 SQLite。不会自动反向同步。

## 开发与验收

```sh
make build check-plugins
go vet ./...
go test -race -count=1 ./...
npm --prefix web run test:browser
```

浏览器验收需 Linux、Node.js 22 以上、Chromium 和 OpenSSL。若 Chromium 没有位于 PATH，可通过 `CHROMIUM_PATH` 指定。测试会建立临时账号、文件目录、数据库和 HTTPS 源，模拟传输层，验证浏览目录、安装确认、更新校验、停用与重启用、设置和账号隔离、批量上传与断点续传。不会接触现有的 Files 实例或正式账号。

`FILES_TEST_PG` 指向允许创建临时 schema 的隔离 PostgreSQL 实例。远程协议测试仅对测试夹具开启，见 [integration_test.go](../integration_test.go)。生产环境无需 Node。健康探针使用 `GET /healthz`，就绪探针使用 `GET /readyz`。
