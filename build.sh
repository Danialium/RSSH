#!/usr/bin/env sh
# Build static zero-dependency CLI + GUI binaries and packages for Linux and Windows.
# Outputs:
#   bin/    - raw executables (rssh and rssh-ui for each target)
#   dist/   - portable archives (.tar.gz / .zip) and installers (.deb / setup .exe)
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$ROOT"
export CGO_ENABLED=0

VERSION=$(sed -n 's/^const version = "\([^"]*\)".*/\1/p' cmd/rssh/main.go | head -n 1)
if [ -z "$VERSION" ]; then
  VERSION="1.0.0"
fi

mkdir -p ./bin ./dist

build_target() {
  os="$1"
  arch="$2"
  arm="$3"
  label="$4"
  ext=""
  if [ "$os" = "windows" ]; then ext=".exe"; fi

  echo "Building ./bin/rssh-$label$ext ($os/$arch)..."
  GOOS="$os" GOARCH="$arch" ${arm:+GOARM=$arm} go build -trimpath -ldflags="-s -w" -o "./bin/rssh-$label$ext" ./cmd/rssh

  gui_ld="-s -w"
  if [ "$os" = "windows" ]; then gui_ld="-s -w -H=windowsgui"; fi
  echo "Building ./bin/rssh-ui-$label$ext ($os/$arch)..."
  GOOS="$os" GOARCH="$arch" ${arm:+GOARM=$arm} go build -trimpath -ldflags="$gui_ld" -o "./bin/rssh-ui-$label$ext" ./cmd/rssh-ui
}

build_target linux amd64 "" linux-amd64
build_target linux arm64 "" linux-arm64
build_target linux arm 7 linux-armv7
build_target windows amd64 "" windows-amd64

# 1. Linux portable tarballs and .deb packages.
sh ./deploy/linux/package.sh

# 2. Windows portable ZIP (files at archive root so the installer can extract it directly).
win_stage="./dist/stage/rssh-$VERSION-windows-amd64"
rm -rf "$win_stage"
mkdir -p "$win_stage"
cp "./bin/rssh-windows-amd64.exe" "$win_stage/rssh.exe"
cp "./bin/rssh-ui-windows-amd64.exe" "$win_stage/rssh-ui.exe"
cp "./README.md" "$win_stage/README.md"
cp "./LICENSE" "$win_stage/LICENSE"
win_zip="./dist/rssh-$VERSION-windows-amd64.zip"
rm -f "$win_zip"

make_zip() {
  stage="$1"
  out="$2"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$stage" "$out" <<'PY'
import os, sys, zipfile
stage, out = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
    for root, _, files in os.walk(stage):
        for name in sorted(files):
            full = os.path.join(root, name)
            z.write(full, os.path.relpath(full, stage))
PY
  elif command -v zip >/dev/null 2>&1; then
    (cd "$stage" && zip -qr "$out" .)
  else
    return 1
  fi
}

if make_zip "$win_stage" "$win_zip"; then
  echo "Packaged $win_zip"
else
  echo "warning: python3/zip not found; skipped $win_zip" >&2
fi

# 3. Windows self-contained installer (embeds the portable ZIP payload).
payload="./cmd/rssh-installer/payload/rssh-windows-amd64.zip"
if [ -f "$win_zip" ]; then
  cleanup_payload() { rm -f "$payload"; }
  trap cleanup_payload EXIT INT TERM
  cp "$win_zip" "$payload"
  echo "Building ./bin/rssh-setup-windows-amd64.exe..."
  GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -H=windowsgui" -o "./bin/rssh-setup-windows-amd64.exe" ./cmd/rssh-installer
  cp "./bin/rssh-setup-windows-amd64.exe" "./dist/rssh-setup-$VERSION-windows-amd64.exe"
  echo "Packaged ./dist/rssh-setup-$VERSION-windows-amd64.exe"
  rm -f "$payload"
  trap - EXIT INT TERM
fi

echo ""
echo "Packaged outputs in ./dist:"
ls -lh ./dist/*.tar.gz ./dist/*.deb ./dist/*.zip ./dist/*.exe 2>/dev/null || true
echo "Raw binaries in ./bin:"
ls -lh ./bin | sed -n '1p;2,$p'
