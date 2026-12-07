#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
# Builds MDTT, the DNS tunnel used to fetch TURN credentials when the VPS is not
# reachable directly (mdtt/, based on MasterDnsVPN, MIT).
# Client -> jniLibs/<abi>/libmdtt.so, server -> assets/mdtt-server-linux-<arch>.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="$ROOT_DIR/mdtt"
ASSETS="$ROOT_DIR/app/src/main/assets"
mkdir -p "$ASSETS"
for arch in amd64 arm64 arm; do
  name=$([[ $arch == arm ]] && echo armv7 || echo "$arch")
  (cd "$SRC" && GOOS=linux GOARCH=$arch GOARM=7 CGO_ENABLED=0 \
    go build -mod=readonly -trimpath -ldflags="-s -w" -o "$ASSETS/mdtt-server-linux-$name" ./cmd/server)
done

# Android runs plain static Linux binaries as the app's child process; no NDK needed.
# On linux/arm64, Go's internal linker (CGO_ENABLED=0) emits PT_LOAD p_align=0x10000 (64 KB >= 16 KB).
read -r -a target_abis <<< "${TARGET_ABIS:-arm64-v8a armeabi-v7a x86_64}"
for abi in "${target_abis[@]}"; do
  case "$abi" in
    arm64-v8a) arch=arm64 ;;
    armeabi-v7a) arch=arm ;;
    x86_64) arch=amd64 ;;
    *) echo "Unsupported ABI: $abi" >&2; exit 1 ;;
  esac
  out="$ROOT_DIR/app/src/main/jniLibs/$abi"
  mkdir -p "$out"
  (cd "$SRC" && GOOS=linux GOARCH=$arch GOARM=7 CGO_ENABLED=0 \
    go build -mod=readonly -trimpath -ldflags="-s -w" -o "$out/libmdtt.so" ./cmd/client)
done
echo "MDTT built"
