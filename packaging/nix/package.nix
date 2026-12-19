{
  lib,
  stdenv,
  src,
  version,
  binutils,
  patchelf,
  makeWrapper,
  ffmpeg,
  poppler-utils,
  rclone,
  _7zz,
  cryptsetup,
}:
stdenv.mkDerivation {
  pname = "files";
  inherit src version;

  nativeBuildInputs = [
    binutils
    patchelf
    makeWrapper
  ];

  dontUnpack = true;
  dontStrip = true;
  dontPatchELF = true;

  installPhase = ''
    runHook preInstall
    archive="$(ar t "$src" | grep -m1 '^data\.tar\.')"
    ar p "$src" "$archive" > "$archive"
    tar -xf "$archive" ./usr/lib/files/files ./usr/bin/files
    mkdir -p "$out/lib/files" "$out/bin"
    mv usr/lib/files/files "$out/lib/files/files"
    mv usr/bin/files "$out/bin/files"
    chmod +x "$out/lib/files/files" "$out/bin/files"

    libdir="${lib.makeLibraryPath [ stdenv.cc.libc ]}"
    patchelf --set-interpreter "$(cat "$NIX_CC/nix-support/dynamic-linker")" \
      --set-rpath "$libdir" "$out/lib/files/files"

    substituteInPlace "$out/bin/files" \
      --replace-fail '/usr/lib/files/files' "$out/lib/files/files"

    wrapProgram "$out/bin/files" \
      --prefix PATH : "${lib.makeBinPath [ ffmpeg poppler-utils rclone _7zz cryptsetup ]}"
    runHook postInstall
  '';

  meta = {
    description = "Self-hosted Linux file manager";
    homepage = "https://github.com/CorrectRoadH/Files";
    license = lib.licenses.gpl3Only;
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    mainProgram = "files";
  };
}
