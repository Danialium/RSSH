#!/usr/bin/env sh
# Package prebuilt RSSH binaries into Linux portable tarballs and .deb packages.
# Usage: sh deploy/linux/package.sh [amd64 arm64 armv7]
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/../.." && pwd)
VERSION=$(sed -n 's/^const version = "\([^"]*\)".*/\1/p' "$ROOT/cmd/rssh/main.go" | head -n 1)
if [ -z "$VERSION" ]; then
  VERSION="1.0.0"
fi

DIST="$ROOT/dist"
BIN="$ROOT/bin"
STAGE="$DIST/stage"
DEBWORK="${TMPDIR:-/tmp}/rssh-deb-pkg.$$"
trap 'rm -rf "$DEBWORK"' EXIT INT TERM
rm -rf "$DEBWORK"
mkdir -p "$DIST" "$STAGE" "$DEBWORK"

ARCHES="${*:-amd64 arm64 armv7}"

for arch in $ARCHES; do
  case "$arch" in
    amd64) debarch="amd64" ;;
    arm64) debarch="arm64" ;;
    armv7|armhf) arch="armv7"; debarch="armhf" ;;
    *) echo "unsupported architecture: $arch" >&2; exit 1 ;;
  esac

  CLI="$BIN/rssh-linux-$arch"
  GUI="$BIN/rssh-ui-linux-$arch"
  if [ ! -f "$CLI" ] || [ ! -f "$GUI" ]; then
    echo "skipping linux/$arch: missing $CLI or $GUI" >&2
    continue
  fi

  # 1. Portable tarball
  portdir="rssh-$VERSION-linux-$arch"
  rm -rf "$STAGE/$portdir"
  mkdir -p "$STAGE/$portdir"
  cp "$CLI" "$STAGE/$portdir/rssh"
  cp "$GUI" "$STAGE/$portdir/rssh-ui"
  cp "$ROOT/README.md" "$STAGE/$portdir/README.md"
  cp "$ROOT/LICENSE" "$STAGE/$portdir/LICENSE"
  chmod 755 "$STAGE/$portdir/rssh" "$STAGE/$portdir/rssh-ui"
  tar -C "$STAGE" -czf "$DIST/$portdir.tar.gz" "$portdir"
  echo "packaged $DIST/$portdir.tar.gz"

  # 2. Debian package
  pkgroot="$DEBWORK/rssh_${VERSION}_${debarch}"
  rm -rf "$pkgroot"
  mkdir -p "$pkgroot/DEBIAN" \
    "$pkgroot/usr/bin" \
    "$pkgroot/usr/share/applications" \
    "$pkgroot/usr/share/icons/hicolor/256x256/apps" \
    "$pkgroot/usr/share/doc/rssh"
  install -m 755 "$CLI" "$pkgroot/usr/bin/rssh"
  install -m 755 "$GUI" "$pkgroot/usr/bin/rssh-ui"
  install -m 644 "$SCRIPT_DIR/rssh.desktop" "$pkgroot/usr/share/applications/rssh.desktop"
  install -m 644 "$ROOT/internal/uiapp/assets/icon.png" "$pkgroot/usr/share/icons/hicolor/256x256/apps/rssh.png"
  install -m 644 "$ROOT/README.md" "$pkgroot/usr/share/doc/rssh/README.md"
  install -m 644 "$ROOT/LICENSE" "$pkgroot/usr/share/doc/rssh/copyright"

  installed_size=$(du -sk "$pkgroot/usr" | cut -f1)
  cat > "$pkgroot/DEBIAN/control" <<EOF
Package: rssh
Version: $VERSION
Section: net
Priority: optional
Architecture: $debarch
Installed-Size: $installed_size
Maintainer: RSSH Maintainers <rssh@users.noreply.github.com>
Depends: ca-certificates
Recommends: xdg-utils | gio
Description: Encrypted remote SSH, SCP/SFTP and terminal without public IP
 RSSH provides encrypted peer-to-peer SSH access between Windows and Linux
 devices using a 9-digit device ID, with a local bilingual web dashboard,
 system tray applet, SFTP file manager and interactive terminals.
EOF

  cat > "$pkgroot/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
EOF
  cat > "$pkgroot/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
EOF
  chmod 755 "$pkgroot/DEBIAN" "$pkgroot/DEBIAN/postinst" "$pkgroot/DEBIAN/postrm"
  chmod 644 "$pkgroot/DEBIAN/control"

  if command -v dpkg-deb >/dev/null 2>&1; then
    dpkg-deb --build --root-owner-group "$pkgroot" "$DIST/rssh_${VERSION}_${debarch}.deb" >/dev/null
    echo "packaged $DIST/rssh_${VERSION}_${debarch}.deb"
  else
    echo "dpkg-deb not found; skipped .deb for $debarch" >&2
  fi
done

echo "Linux packaging complete (version $VERSION)."
