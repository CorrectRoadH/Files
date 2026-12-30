# Files

面向 Linux 的自托管文件管理器。你的文件原样留在自己的磁盘上，打开浏览器即可管理、预览、搜索与编辑。单程序开箱即用，全中文界面。

## 功能一览

- **日常文件管理与回收站**：浏览、筛选、上传、下载、新建文件夹、重命名、移动和复制；同名冲突永不静默覆盖；删除默认移入可按原路径恢复的回收站；顶部可点击路径面包屑与全局 `⌘K` 快捷搜索。
- **画廊与在线预览**：支持图片缩放与手势画廊、PDF 预览、音视频流式播放（多音轨、内外挂字幕与 fMP4 自动转码回退）及常见文本查看。
- **搜索与压缩包**：内置后台持久化文件索引与 `⌘K` 流式检索，支持多词、路径、通配符、`ext:`/`type:`/`size:` 筛选、结果高亮、已挂载 VeraCrypt 加密卷内存搜索及正文检索（文本、Office 文档与 PDF）；查看文件夹大小与磁盘剩余空间；在线预览、打包 ZIP 与安全解压（ZIP / TAR / TAR.GZ / 7z / RAR）。
- **在线编辑与历史版本**：直接在浏览器编辑 UTF-8 文本并保留最近 30 个历史版本，可随时对比与回退。
- **多用户与安全登录**：按用户与用户组分目录控制读取、下载、写入与删除权限；支持双重验证（TOTP 与一次性恢复码）、通行密钥（Passkey）、单点登录（OIDC）、可撤销 API 令牌与活动审计。
- **统一存储与按需扩展**：从 GitHub 在线目录或自建扩展仓库热安装 SMB、WebDAV、S3、**纯用户态 VeraCrypt 加密卷**、EPUB 阅读器、SHA-256 校验、查重、空间分析、文件备注等插件；支持官方精选标签筛选、清单/运行时多语言（`i18n`）与后台任务队列。

## 连接 NAS、挂载加密卷与安装插件

1. **安装插件**：管理员打开「设置 → 插件」，Files 读取 [官方目录](https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/catalog.json)（初始只内置本地文件系统，也可在「来源」添加 Raycast 风格扩展仓库或私有 `catalog.json`）。点击顶部官方标签可按分类筛选，点击「安装」（蓝色）核对权限与 SHA-256 后即可热生效；有新版本时显示绿色「更新」按钮，更新无需重启服务。
2. **连接 SMB / WebDAV / S3**：安装「SMB 共享」后进入「SMB 共享 设置」，填写服务器、用户名与密码（**共享名称可留空**，留空即列出整台服务器的全部共享），点击「连接并浏览」即自动用 `FILES_MASTER_KEY` 加密保存凭据并出现在左侧「位置」。远程目录支持**与本地一致的右键菜单与快捷键**（`⌘C/⌘X/⌘V` 跨位置复制粘贴、流式无上限下载、上传、新建、重命名、移动、删除、媒体/文本在线预览编辑），远程 ↔ 本地单文件与整文件夹复制全部走「后台任务」队列并实时显示进度与速率。
3. **创建与挂载 VeraCrypt 加密卷**：安装「VeraCrypt 加密卷」后无需任何额外设置页，也不需要 root / FUSE / `cryptsetup`。直接在本地目录点 `+ 新建` 或右键空白处选择「新建加密卷 (.hc)」，或直接点击/右键已有 `.hc` 文件选择「挂载加密卷」，输入密码后即出现在左侧「位置」，支持完整读写、双向后台任务复制与一键「锁定并卸载」。

市场和插件仅供管理员浏览器会话使用。更多插件分类最佳实践、官方标签、双层 `i18n` 与 `ctx.location` 存储上下文开发说明见 [插件开发手册](plugins/README.md)。

---

## 安装方式

三种方式默认均使用内置 SQLite，文件目录与数据库目录相互隔离，默认仅绑定本机 `127.0.0.1:8317`。

### 方式一：Docker Compose（推荐）

适合大多数 Linux 服务器或 NAS。镜像已内置 `ffmpeg`、`poppler-utils` 与 `rclone`，媒体预览、PDF 正文检索和远程共享开箱即用。

1. 创建部署目录并下载配置：

```sh
mkdir -p files/data && cd files
sudo chown 10001:10001 data    # 仅用于刚创建的空目录
curl -fsSLO https://raw.githubusercontent.com/CorrectRoadH/Files/main/deploy/compose.yaml
```

2. 创建 `.env` 设置首个管理员账号（密码长度 12–72 字节）：

```sh
cat > .env <<'EOF'
FILES_ADMIN=admin
FILES_PASSWORD=请替换为至少12位的强密码
EOF
chmod 600 .env
```

3. 启动服务：

```sh
docker compose up -d
```

打开 <http://127.0.0.1:8317> 登录。首次登录成功后，从 `.env` 中删除 `FILES_PASSWORD` 行并执行 `docker compose up -d` 即可。

> **升级**：`docker compose pull && docker compose up -d`

---

### 方式二：Debian / Ubuntu（`.deb` 安装包）

适合希望直接在宿主机上运行或由 `systemd` 托管的用户，无需 Docker。

1. 从 [Releases](https://github.com/CorrectRoadH/Files/releases) 下载对应架构（`amd64` 或 `arm64`）的 `.deb` 与 `SHA256SUMS` 并校验安装：

```sh
sha256sum --check --ignore-missing SHA256SUMS
sudo apt update
sudo apt install ./files_*_"$(dpkg --print-architecture)".deb
```

如需媒体缩略图/字幕、PDF 首页预览与正文搜索、SMB/WebDAV/S3 远程共享或 7z 解压支持，建议一并安装推荐组件（VeraCrypt 加密卷已内置纯 Go 实现，无需 `cryptsetup`）：

```sh
sudo apt install ffmpeg poppler-utils rclone 7zip
```

2. **以当前用户直接启动**（默认使用 `~/Files` 与 `~/.local/state/files/files.sqlite`）：

```sh
files
```

仅限直接监听回环地址且未配置公开 URL 时，可在 <http://localhost:8317> 设置首个管理员。对外提供服务前先完成初始化，或使用环境变量指定初始管理员。

3. **或以 `systemd` 系统服务运行**（自动创建 `files` 用户、`/var/lib/files/data` 与 `/var/lib/files/db`）：

```sh
sudo nano /etc/files/files.env   # 取消注释并填写 FILES_ADMIN 与 FILES_PASSWORD
sudo systemctl enable --now files
sudo systemctl status files
```

打开 <http://127.0.0.1:8317> 完成首次登录，随后可从配置文件移除 `FILES_PASSWORD` 并执行 `sudo systemctl restart files`。

> **升级**：下载新版 `.deb` 后直接 `sudo apt install ./files_*_*.deb`，已有配置与数据会自动保留并重启服务。

---

### 方式三：NixOS（Flake / 预编译包）

支持直接运行官方预编译 Release 包（免去本机编译 Go 与前端）或通过 `services.files` 模块接入 NixOS 配置，默认已附带 `ffmpeg`、`poppler-utils`、`rclone` 与 `_7zz`（VeraCrypt 加密卷为纯 Go 用户态实现，无需 root/FUSE/外部依赖）。

- **临时体验 / 直接运行**：

```sh
nix run 'https://github.com/CorrectRoadH/Files/releases/latest/download/files-nix.tar.gz'
```

- **NixOS 系统服务**：在系统 `flake.nix` 中引入 Release 包（推荐使用 `releases/latest/download/files-nix.tar.gz`，实际版本与 `narHash` 会由 `flake.lock` 确定性锁定，配合 `nix flake update files` 即可自动跟进新版；如需固定某版也可写具体 tag，或直接指向 `github:CorrectRoadH/Files/main` 从源码编译）：

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    files = {
      url = "https://github.com/CorrectRoadH/Files/releases/latest/download/files-nix.tar.gz";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { nixpkgs, files, ... }: {
    nixosConfigurations.my-host = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        files.nixosModules.default
        ./configuration.nix
      ];
    };
  };
}
```

在 `configuration.nix` 中声明服务（初始密码与 `FILES_MASTER_KEY` 建议通过 `sops-nix` / `agenix` 生成 `environmentFile`，不要明文写入 Nix 配置）：

```nix
{
  services.files = {
    enable = true;
    host = "127.0.0.1";
    port = 8317;
    dataDir = "/var/lib/files/data";
    stateDir = "/var/lib/files/db";
    cacheDir = "/var/cache/files";
    publicUrl = "https://files.example.com"; # 仅本机使用时可省略
    environmentFile = "/run/secrets/files.env"; # 含 FILES_ADMIN / FILES_PASSWORD / FILES_MASTER_KEY 等
  };
}
```

执行 `sudo nixos-rebuild switch` 生效；首次登录完成后可从 `environmentFile` 中移除 `FILES_PASSWORD`。

> **升级与自动维护**：使用 `releases/latest/download/files-nix.tar.gz` 时，执行 `nix flake update files && sudo nixos-rebuild switch` 即可平滑升级到最新预编译 Release；若配合 CI 定时 `nix flake update` 与 `system.autoUpgrade` / `comin` 等拉取式 GitOps，可在发版后自动完成锁文件更新与滚动部署，无需手工修改版本号。

---

## 常用配置

### 公网或局域网访问

Files 默认只监听本机回环地址，不直接裸露到公网。

- **域名公网访问（推荐）**：在前面放置 Nginx、Caddy 等 HTTPS 反向代理转发到 `127.0.0.1:8317`，并设置环境变量 `FILES_PUBLIC_URL=https://files.example.com`（通行密钥与 OIDC 登录会使用该地址）。
- **局域网访问**：可按需设置 `FILES_PUBLIC_URL=http://<机器IP>:8317`；Docker 方式可在 `.env` 中加 `FILES_BIND=0.0.0.0`，宿主机安装可设置 `FILES_HOST=0.0.0.0` 并放行对应防火墙端口。

### 接入 MCP 客户端

管理员打开「设置 → MCP 服务」，启用并保存后创建专用令牌。复制页面上的端点和 Claude Code、Codex 或 Cursor 配置，将令牌放在客户端环境变量或密钥设置中。令牌在创建时显示一次，也可以在设置页撤销。

MCP 默认停用，启用后默认只读。目录白名单按 `FILES_ROOT` 下的相对路径配置，账号权限继续生效。写入和移入回收站可以分别开启。文本读取单次最多 256 KiB，PDF 正文提取使用 Poppler 的 `pdftotext`。配置 `FILES_PUBLIC_URL` 与 `FILES_OIDC_ISSUER` 后，服务同时提供 RFC 9728 元数据。

### 开启双重验证（TOTP）

生成一条 32 字节 Base64 密钥并写入 `FILES_MASTER_KEY`：

```sh
openssl rand -base64 32
```

主密钥还保护已保存的远程凭据和插件机密。请在数据库外单独备份，迁移时保留同一密钥。

### 切换到 PostgreSQL

默认使用 SQLite，用户或数据量增大后可随时离线迁移到 PostgreSQL：

1. 停止当前 Files 实例，准备一个全新的空 PostgreSQL 数据库。
2. 执行离线迁移（会自动先做 SQLite 快照并逐条校验账号与设置，登录会话不迁移）：

```sh
DATABASE_DRIVER=postgresql \
DATABASE_URL="postgres://user:pass@host:5432/files?sslmode=require" \
  files migrate /var/lib/files/db/files.sqlite /var/lib/files/db/backup.sqlite
```

3. 将服务配置改为 `DATABASE_DRIVER=postgresql` 与新的 `DATABASE_URL` 后重启，并保留旧 SQLite 文件用于回退。

### 备份与使用须知

- **目录与数据分离**：文件目录（`FILES_ROOT`）请使用独立目录，不要把数据库文件、备份文件或敏感系统挂载点放进其中。
- **回收站无自动清理**：`.files-trash` 位于文件根目录顶层，备份业务文件时请一并保留。
- **文件系统要求**：常规 Linux 文件系统（如 ext4、XFS、btrfs、ZFS）及 `bindfs` 挂载；同文件系统内优先使用 `renameat2(RENAME_NOREPLACE)` 原子发布，跨文件系统自动降级为校验拷贝后发布。

---

## 进阶与开源许可

- 架构说明、接口契约与开发测试方式见 [docs/design.md](docs/design.md)、[docs/extension-runtime.md](docs/extension-runtime.md) 与 [plugins/](plugins/)；从源码自行构建可执行 `make build` / `make test`。
- 插件入口选型、界面与发布评审见 [Files 插件人机界面与开发设计指南](docs/plugin-hig.md)。
- 本项目基于 [GPL-3.0](LICENSE) 协议开源。
