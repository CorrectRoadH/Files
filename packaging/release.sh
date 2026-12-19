#!/bin/bash
set -euo pipefail
: "${VERSION:?}" "${TAG:?}" "${OUT:?}"

rm -rf "$OUT/files-nix"
mkdir -p "$OUT/files-nix"
cp packaging/nix/flake.nix packaging/nix/package.nix "$OUT/files-nix/"
cp nix/module.nix "$OUT/files-nix/module.nix"

cd "$OUT"
# nFPM maps the SemVer prerelease separator to Debian's "~" so a
# prerelease sorts before its final release. Filenames retain SemVer.
deb_version="${VERSION/-/\~}"
for arch in amd64 arm64; do
  file="files_${VERSION}_${arch}.deb"
  if [[ "$(dpkg-deb -f "$file" Architecture)" != "$arch" || "$(dpkg-deb -f "$file" Version)" != "$deb_version" ]]; then
    echo "Expected $file to contain $arch version $deb_version" >&2
    dpkg-deb -f "$file" Architecture Version >&2
    exit 1
  fi
  tar -tzf "files_${VERSION}_linux_${arch}.tar.gz" files >/dev/null
done

jq -n --arg tag "$TAG" --arg version "$VERSION" \
  --arg amd64 "$(sha256sum "files_${VERSION}_amd64.deb" | cut -d' ' -f1)" \
  --arg arm64 "$(sha256sum "files_${VERSION}_arm64.deb" | cut -d' ' -f1)" \
  '{tag:$tag,version:$version,hashes:{amd64:$amd64,arm64:$arm64}}' >files-nix/release.json

tar -czf files-nix.tar.gz files-nix
rm -rf files-nix
sha256sum *.deb *.tar.gz >SHA256SUMS
