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
            npmDepsHash = "sha256-Suo1oK8JBv+OYt7fC/hTxbJDX5kAuv7p1DuOGpGwC6o=";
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
            vendorHash = "sha256-vNahlssKoS23kOVqdYB/mzXFVd9tzWQpTzExDbbP1MU=";
            env.CGO_ENABLED = 1;
            nativeBuildInputs = [ pkgs.makeWrapper ];
            subPackages = [ "." ];
            preBuild = ''
              rm -rf web/dist
              cp -r ${web} web/dist
            '';
            postInstall = ''
              if [ -f "$out/bin/Files" ]; then mv "$out/bin/Files" "$out/bin/files"; fi
              wrapProgram "$out/bin/files" --prefix PATH : "${pkgs.lib.makeBinPath (with pkgs; [ ffmpeg poppler-utils rclone _7zz cryptsetup ])}"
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
