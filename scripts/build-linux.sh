#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
arch="${GOARCH:-$(go env GOHOSTARCH)}"
version="${VERSION:-0.0.0-dev}"
out="${OUT_DIR:-dist}"
case "${1:-}" in
  ""|--native) ;;
  *) echo "Usage: bash scripts/build-linux.sh [--native]" >&2; exit 1 ;;
esac
if [[ "${1:-}" == "--native" ]] && ! command -v nfpm >/dev/null; then
  echo "Install nFPM to build .deb and .rpm packages." >&2
  exit 1
fi
case "$arch" in
  amd64|arm64|loong64|mips64le|riscv64) ;;
  *) echo "Unsupported Linux GOARCH: $arch" >&2; exit 1 ;;
esac
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-dev)?$ ]]; then
  echo "VERSION must be X.Y.Z or X.Y.Z-dev" >&2
  exit 1
fi

mkdir -p "$out"
stage="$(mktemp -d)"
trap 'rm -rf -- "$stage"' EXIT
name="Linzhuo-${version}-linux-${arch}"
package="$stage/$name"
mkdir "$package"
export GOOS=linux GOARCH="$arch" CGO_ENABLED=0
ldflags="-s -w -X lanremote/internal/update.BuildVersion=$version"
go build -trimpath -ldflags "$ldflags" -o "$package/linzhuo" ./cmd/lanremote-desktop
go build -trimpath -ldflags "$ldflags" -o "$package/lanremote" ./cmd/lanremote
cp README.md LICENSE THIRD-PARTY-NOTICES.txt assets/brand/OFL-Yongle.txt "$package/"

# NTFS does not preserve ELF executable bits when building under Git Bash.
tar --owner=0 --group=0 --mode=755 -cf "$stage/$name.tar" -C "$stage" "$name/linzhuo" "$name/lanremote"
tar --owner=0 --group=0 --mode=644 -rf "$stage/$name.tar" -C "$stage" \
  "$name/README.md" "$name/LICENSE" "$name/THIRD-PARTY-NOTICES.txt" "$name/OFL-Yongle.txt"
gzip -1 "$stage/$name.tar"
formats=(tar.gz)
if [[ "${1:-}" == "--native" ]]; then
  cp scripts/linux/nfpm.yaml scripts/linux/cn.zj-ai.linzhuo.desktop assets/brand/linzhuo-app-icon.png "$package/"
  export VERSION="$version"
  for format in deb rpm; do
    (cd "$package" && nfpm package --config nfpm.yaml --packager "$format" --target "../$name.$format")
    formats+=("$format")
  done
fi
for format in "${formats[@]}"; do
  mv -- "$stage/$name.$format" "$out/"
  printf '%s\n' "$out/$name.$format"
done
