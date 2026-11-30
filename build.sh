#!/usr/bin/env sh
# Cross-compile static lanchat binaries for every platform into dist/.
set -eu
cd "$(dirname "$0")"
VERSION="${VERSION:-$(date +%Y.%m.%d)}"
rm -rf dist && mkdir -p dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${target%/*}; arch=${target#*/}
  out="dist/lanchat-$os-$arch"
  [ "$os" = windows ] && out="$out.exe"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$out" .
  echo "built $out"
done
(cd dist && if command -v sha256sum >/dev/null; then sha256sum lanchat-*; else shasum -a 256 lanchat-*; fi > checksums.txt)
echo "wrote dist/checksums.txt"
