# Files

面向 Linux 的自托管文件管理器。你的文件原样留在自己的磁盘上，打开浏览器即可管理、预览、搜索、编辑与分享。单程序开箱即用，全中文界面。

## 功能一览

- **日常文件管理与回收站**：浏览、筛选、上传、下载、新建文件夹、重命名、移动和复制；同名冲突永不静默覆盖；删除默认移入可按原路径恢复的回收站。
- **画廊与在线预览**：支持图片缩放与手势画廊、PDF 预览、音视频流式播放（多音轨与内外挂字幕）及常见文本查看。
- **搜索与压缩包**：按文件名、通配符或正文（文本、Office 文档与 PDF）快速检索；查看文件夹大小与磁盘剩余空间；在线预览、打包 ZIP 与安全解压（ZIP / TAR / TAR.GZ）。
- **在线编辑与历史版本**：直接在浏览器编辑 UTF-8 文本并保留最近 30 个历史版本，可随时对比与回退。
- **安全分享**：创建公开链接或指定站内用户分享，独立控制密码、有效期、下载与上传权限，随时撤销。
- **多用户与安全登录**：按用户与用户组分目录控制读取、下载、写入与删除权限；支持双重验证（TOTP 与一次性恢复码）、通行密钥（Passkey）、单点登录（OIDC）、可撤销 API 令牌与活动审计。
- **按需扩展**。从 GitHub 在线目录安装 SMB、S3、WebDAV、EPUB 阅读器、查重、文件备注等插件。安装后独立更新。

## 连接 NAS 与安装插件

1. 管理员打开「插件」，Files 读取 [官方目录](https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/catalog.json)。初始安装只有本地文件系统。浏览市场和检查更新只请求目录 JSON。
2. 找到「SMB 共享」，点击「安装」，核对下载地址、版本、权限和 SHA-256，再点击「下载并安装」。服务端需要安装支持 SMB 的 rclone。
3. 打开「SMB 共享 设置」，填写服务器、端口、共享名、用户名和密码，点击「连接并浏览」。连接会立即出现在左侧「位置」。可添加多条连接。远程位置支持只读浏览、预览、下载和导入本地，单文件上限 32 MiB。
4. 重新打开市场或选择「检查更新」。在「已安装」中确认新版本即可更新，保留配置、数据和停用状态。停用会撤下入口，卸载时可选择是否清除数据。

市场和插件仅供管理员浏览器会话使用。临时密码离开位置或闲置 5 分钟会清除，配置 `FILES_MASTER_KEY` 后可选择加密保存。更多源、钩子、设置页和持久化示例见 [插件开发指南](plugins/README.md)。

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

如需媒体缩略图/字幕、PDF 首页预览与正文搜索、SMB 或 VeraCrypt 扩展支持，建议一并安装推荐组件：

```sh
sudo apt install ffmpeg poppler-utils rclone cryptsetup 7zip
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

支持直接运行官方预编译 Release 包（免去本机编译）或通过 `services.files` 模块接入 NixOS 配置，默认已附带 `ffmpeg`、`poppler-utils` 与 `rclone`。

- **临时体验 / 直接运行**：

```sh
nix run 'https://github.com/CorrectRoadH/Files/releases/latest/download/files-nix.tar.gz'
```

- **NixOS 系统服务**：在系统 `flake.nix` 中引入 Release 包（如需锁定版本，将 `latest/download` 替换为具体 tag）或本仓库：

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    files.url = "https://github.com/CorrectRoadH/Files/releases/latest/download/files-nix.tar.gz";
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

在 `configuration.nix` 中声明服务（初始密码与密钥请放在 `environmentFile`，不要写入 Nix 配置）：

```nix
{
  services.files = {
    enable = true;
    port = 8317;
    dataDir = "/var/lib/files/data";
    stateDir = "/var/lib/files/db";
    publicUrl = "https://files.example.com"; # 仅本机使用时可省略
    environmentFile = "/run/secrets/files.env"; # 含 FILES_ADMIN / FILES_PASSWORD / FILES_MASTER_KEY 等
  };
}
```

执行 `sudo nixos-rebuild switch` 生效；首次登录完成后可从 `environmentFile` 中移除 `FILES_PASSWORD`。

---

## 常用配置

### 公网或局域网访问

Files 默认只监听本机回环地址，不直接裸露到公网。

- **域名公网访问（推荐）**：在前面放置 Nginx、Caddy 等 HTTPS 反向代理转发到 `127.0.0.1:8317`，并设置环境变量 `FILES_PUBLIC_URL=https://files.example.com`（通行密钥、OIDC 登录和外部分享链接都会使用该地址）。
- **局域网访问**：可按需设置 `FILES_PUBLIC_URL=http://<机器IP>:8317`；Docker 方式可在 `.env` 中加 `FILES_BIND=0.0.0.0`，宿主机安装可设置 `FILES_HOST=0.0.0.0` 并放行对应防火墙端口。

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
- **文件系统要求**：需要支持硬链接与 `renameat2` 的常规 Linux 文件系统（如 ext4、XFS、btrfs、ZFS）。

---

## 进阶与开源许可

- 架构说明、接口契约与开发测试方式见 [docs/design.md](docs/design.md)、[docs/extension-runtime.md](docs/extension-runtime.md) 与 [plugins/](plugins/)；从源码自行构建可执行 `make build` / `make test`。
- 本项目基于 [GPL-3.0](LICENSE) 协议开源。
