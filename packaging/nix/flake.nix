{
  description = "Files Linux 预编译包与 NixOS 服务模块";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      lib = nixpkgs.lib;
      release = builtins.fromJSON (builtins.readFile ./release.json);
      arches = {
        x86_64-linux = "amd64";
        aarch64-linux = "arm64";
      };
    in
    {
      packages = lib.mapAttrs (system: arch:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          src = pkgs.fetchurl {
            url = "https://github.com/CorrectRoadH/Files/releases/download/${release.tag}/files_${release.version}_${arch}.deb";
            sha256 = release.hashes.${arch};
          };
          pkg = pkgs.callPackage ./package.nix {
            inherit src;
            inherit (release) version;
          };
        in
        {
          default = pkg;
          files = pkg;
        }
      ) arches;

      nixosModules = {
        default = import ./module.nix self;
        files = import ./module.nix self;
      };
    };
}
