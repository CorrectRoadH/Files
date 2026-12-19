{
  description = "Files - Linux 自托管文件管理器";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
    in
    {
      packages = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          web = pkgs.buildNpmPackage {
            pname = "files-web";
            version = self.shortRev or "dev";
            src = ./web;
            # 首次构建或更新 web/package-lock.json 后，请按 nix build 提示回填实际 SRI 哈希
            npmDepsHash = pkgs.lib.fakeHash;
            installPhase = ''
              runHook preInstall
              cp -r dist "$out"
              runHook postInstall
            '';
          };
          files = pkgs.buildGoModule {
            pname = "files";
            version = self.shortRev or "dev";
            src = self;
            # 首次构建或更新 go.mod / go.sum 后，请按 nix build 提示回填实际 SRI 哈希
            vendorHash = pkgs.lib.fakeHash;
            env.CGO_ENABLED = 1;
            subPackages = [ "." ];
            preBuild = ''
              rm -rf web/dist
              cp -r ${web} web/dist
            '';
            postInstall = ''
              mv "$out/bin/Files" "$out/bin/files" 2>/dev/null || true
            '';
            meta = with pkgs.lib; {
              description = "Self-hosted Linux file manager";
              homepage = "https://github.com/CorrectRoadH/Files";
              license = licenses.gpl3Only;
              platforms = platforms.linux;
              mainProgram = "files";
            };
          };
        in
        {
          default = files;
          inherit files;
        }
      );

      nixosModules = {
        default = import ./nix/module.nix self;
        files = import ./nix/module.nix self;
      };
    };
}
