flake:
{ config, lib, pkgs, ... }:

let
  cfg = config.services.files;
  defaultPkg = flake.packages.${pkgs.stdenv.hostPlatform.system}.default;
in
{
  options.services.files = {
    enable = lib.mkEnableOption "Files 自托管文件管理器";

    package = lib.mkOption {
      type = lib.types.package;
      default = defaultPkg;
      defaultText = lib.literalExpression "inputs.files.packages.\${pkgs.stdenv.hostPlatform.system}.default";
      description = "Files 可执行软件包。";
    };

    user = lib.mkOption {
      type = lib.types.str;
      default = "files";
      description = "运行 Files 服务的系统用户。";
    };

    group = lib.mkOption {
      type = lib.types.str;
      default = "files";
      description = "运行 Files 服务的系统用户组。";
    };

    host = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1";
      description = "监听地址，默认仅绑定本机回环。";
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 8317;
      description = "HTTP 监听端口。";
    };

    dataDir = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/files/data";
      description = "业务文件根目录（FILES_ROOT）。";
    };

    stateDir = lib.mkOption {
      type = lib.types.path;
      default = "/var/lib/files/db";
      description = "数据库与运行状态目录，必须位于 dataDir 之外。";
    };

    databaseDriver = lib.mkOption {
      type = lib.types.enum [ "sqlite" "postgresql" ];
      default = "sqlite";
      description = "数据库类型。";
    };

    databaseUrl = lib.mkOption {
      type = lib.types.str;
      default = "${cfg.stateDir}/files.sqlite";
      defaultText = lib.literalExpression ''"${"\${config.services.files.stateDir}"}/files.sqlite"'';
      description = "SQLite 绝对路径或 PostgreSQL 连接 URL（含密码的 URL 建议通过 environmentFile 传入）。";
    };

    publicUrl = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "https://files.example.com";
      description = "对外访问地址（FILES_PUBLIC_URL），用于通行密钥与 OIDC 登录回调。";
    };

    cacheDir = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/var/cache/files";
      description = "磁盘缓存目录（FILES_CACHE_DIR，存放缩略图、搜索索引快照与 PDF 文本缓存），必须位于 dataDir 之外；留空则仅使用内存。";
    };

    uploadStageDir = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/var/cache/files/uploads";
      description = "可选的分片上传暂存目录（FILES_UPLOAD_DIR）；留空时优先在目标卷的 .files-uploads 同卷暂存以支持 O(1) 原子发布。";
    };

    pluginOrigins = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "https://plugins.example.com" ];
      description = "允许管理员添加为自定义插件源的额外 HTTPS origin（FILES_PLUGIN_ORIGINS）。";
    };

    pluginServices = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/etc/files/services.json";
      description = "运维托管的内部插件服务绑定文件绝对路径（FILES_PLUGIN_SERVICES），必须位于 dataDir 之外。";
    };

    environmentFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/run/secrets/files.env";
      description = "存放敏感配置（如 FILES_ADMIN、FILES_PASSWORD、FILES_MASTER_KEY、DATABASE_URL）的环境文件。";
    };

    extraPackages = lib.mkOption {
      type = lib.types.listOf lib.types.package;
      default = with pkgs; [ ffmpeg poppler-utils rclone _7zz ];
      defaultText = lib.literalExpression "with pkgs; [ ffmpeg poppler-utils rclone _7zz ]";
      description = "附加到服务 PATH 中的辅助工具（媒体预览、PDF 正文检索、远程共享、压缩包）。";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "是否在防火墙放行监听端口。";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = !(lib.hasPrefix "${toString cfg.dataDir}/" "${toString cfg.stateDir}/");
        message = "services.files.stateDir 不能位于 services.files.dataDir 之内。";
      }
      {
        assertion = cfg.cacheDir == null || !(lib.hasPrefix "${toString cfg.dataDir}/" "${toString cfg.cacheDir}/");
        message = "services.files.cacheDir 不能位于 services.files.dataDir 之内。";
      }
      {
        assertion = cfg.pluginServices == null || !(lib.hasPrefix "${toString cfg.dataDir}/" "${toString cfg.pluginServices}/");
        message = "services.files.pluginServices 不能位于 services.files.dataDir 之内。";
      }
    ];

    users.users = lib.mkIf (cfg.user == "files") {
      files = {
        isSystemUser = true;
        group = cfg.group;
        home = "/var/lib/files";
        description = "Files self-hosted file manager";
      };
    };

    users.groups = lib.mkIf (cfg.group == "files") {
      files = { };
    };

    systemd.tmpfiles.rules = [
      "d ${toString cfg.dataDir} 0700 ${cfg.user} ${cfg.group} -"
      "d ${toString cfg.stateDir} 0700 ${cfg.user} ${cfg.group} -"
    ] ++ lib.optional (cfg.cacheDir != null)
      "d ${toString cfg.cacheDir} 0700 ${cfg.user} ${cfg.group} -";

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ cfg.port ];

    systemd.services.files = {
      description = "Files self-hosted file manager";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      wantedBy = [ "multi-user.target" ];

      path = cfg.extraPackages;

      environment = {
        FILES_HOST = cfg.host;
        FILES_PORT = toString cfg.port;
        FILES_ROOT = toString cfg.dataDir;
        FILES_PLUGIN_STATE_DIR = "${toString cfg.stateDir}/plugin-state";
        DATABASE_DRIVER = cfg.databaseDriver;
        DATABASE_URL = cfg.databaseUrl;
      } // lib.optionalAttrs (cfg.publicUrl != null) {
        FILES_PUBLIC_URL = cfg.publicUrl;
      } // lib.optionalAttrs (cfg.cacheDir != null) {
        FILES_CACHE_DIR = toString cfg.cacheDir;
      } // lib.optionalAttrs (cfg.uploadStageDir != null) {
        FILES_UPLOAD_DIR = toString cfg.uploadStageDir;
      } // lib.optionalAttrs (cfg.pluginOrigins != [ ]) {
        FILES_PLUGIN_ORIGINS = lib.concatStringsSep "," cfg.pluginOrigins;
      } // lib.optionalAttrs (cfg.pluginServices != null) {
        FILES_PLUGIN_SERVICES = toString cfg.pluginServices;
      };

      serviceConfig = {
        Type = "simple";
        User = cfg.user;
        Group = cfg.group;
        ExecStart = "${lib.getExe cfg.package}";
        WorkingDirectory = toString cfg.stateDir;
        Restart = "on-failure";
        RestartSec = "5s";
        EnvironmentFile = lib.mkIf (cfg.environmentFile != null) cfg.environmentFile;

        NoNewPrivileges = true;
        PrivateTmp = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        ReadWritePaths = [
          (toString cfg.dataDir)
          (toString cfg.stateDir)
        ] ++ lib.optional (cfg.cacheDir != null) (toString cfg.cacheDir)
          ++ lib.optional (cfg.uploadStageDir != null) (toString cfg.uploadStageDir);
      };
    };
  };
}
