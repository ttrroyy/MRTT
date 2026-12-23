#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
# Builds mrtt-panel, the API and web page for a VPS, with everything it installs
# on servers inside. Usage: scripts/build-panel.sh [amd64 arm64 armv7]
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APP="$ROOT_DIR/app/src/main"
ASSETS="$ROOT_DIR/panel/assets"
OUT="$ROOT_DIR/dist/panel"
version="$(sed -nE 's/^ *versionName = "([^"]+)"/\1/p' "$ROOT_DIR/app/build.gradle.kts")"
test -n "$version"

find "$ASSETS" -type f ! -name .gitkeep -delete
rm -rf "$OUT"
mkdir -p "$ASSETS" "$OUT"
cp "$APP"/assets/{deploy,cascade-exit,cascade-deploy}.sh "$APP"/res/font/geologica_{regular,medium,bold}.ttf "$ASSETS/"

build() { # directory package output flags
  (cd "$ROOT_DIR/$1" && GOOS=linux GOARCH="${arch/armv7/arm}" GOARM=7 CGO_ENABLED=0 \
    go build -mod=readonly -trimpath -ldflags="-s -w ${4:-}" -o "$3" "$2")
}

# A panel of any architecture installs MRTT on servers of any other one.
for arch in amd64 arm64 armv7; do
  build . ./server "$ASSETS/server-linux-$arch"
  build go_client . "$ASSETS/cascade-linux-$arch" -checklinkname=0
  build mdtt ./cmd/server "$ASSETS/mdtt-server-linux-$arch"
  gzip -9n "$ASSETS"/{server,cascade,mdtt-server}-linux-"$arch"
done

[ $# -gt 0 ] || set -- amd64 arm64 armv7
for arch in "$@"; do
  build . ./panel "$OUT/mrtt-panel-linux-$arch" "-X main.version=$version"
done
cp "$ROOT_DIR/panel/install.sh" "$OUT/mrtt-panel-install.sh"
(cd "$OUT" && sha256sum mrtt-panel-* > mrtt-panel-SHA256SUMS.txt)
ls -lh "$OUT"
