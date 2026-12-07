#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO_DIR="$ROOT_DIR/go_client"
ABI="${1:-arm64-v8a}"
API_LEVEL="${ANDROID_NATIVE_API_LEVEL:-21}"
NDK_DIR="${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-}}"
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*) HOST_TAG=windows-x86_64 ;;
  Linux) HOST_TAG=linux-x86_64 ;;
  Darwin) HOST_TAG=darwin-x86_64 ;;
  *) echo "Unsupported Android build host" >&2; exit 1 ;;
esac

case "$ABI" in
  arm64-v8a)
    GOARCH="arm64"
    CLANG_PREFIX="aarch64-linux-android"
    ;;
  armeabi-v7a)
    GOARCH="arm"
    CLANG_PREFIX="armv7a-linux-androideabi"
    ;;
  x86_64)
    GOARCH="amd64"
    CLANG_PREFIX="x86_64-linux-android"
    ;;
  *)
    echo "Unsupported ABI: $ABI" >&2
    exit 1
    ;;
esac

if [[ -z "$NDK_DIR" && -f "$ROOT_DIR/local.properties" ]]; then
  SDK_DIR="$(grep -E '^sdk\.dir=' "$ROOT_DIR/local.properties" | head -n1 | cut -d= -f2- | sed -e 's/\r$//' -e 's/\\:/:/g' -e 's/\\\\/\\/g' || true)"
  if [[ "$HOST_TAG" == windows-x86_64 ]] && [[ -n "$SDK_DIR" ]] && command -v cygpath >/dev/null 2>&1; then
    SDK_DIR="$(cygpath -u "$SDK_DIR")"
  fi
  if [[ -n "$SDK_DIR" ]]; then
    NDK_DIR="$(find "$SDK_DIR/ndk" -maxdepth 1 -mindepth 1 -type d 2>/dev/null | sort -V | tail -n1 || true)"
  fi
fi

if [[ -z "$NDK_DIR" && -n "${ANDROID_SDK_ROOT:-}" ]]; then
  NDK_DIR="$(find "$ANDROID_SDK_ROOT/ndk" -maxdepth 1 -mindepth 1 -type d 2>/dev/null | sort -V | tail -n1 || true)"
fi

if [[ -z "$NDK_DIR" ]]; then
  echo "NDK not found. Set ANDROID_NDK_HOME or install NDK via Android Studio." >&2
  exit 1
fi

TOOLCHAIN="$NDK_DIR/toolchains/llvm/prebuilt/$HOST_TAG/bin"
CLANG="$TOOLCHAIN/clang"
OUT_DIR="$ROOT_DIR/app/src/main/jniLibs/$ABI"
mkdir -p "$OUT_DIR"

if [[ "$HOST_TAG" == windows-x86_64 ]]; then
  CLANG="$(cygpath -m "$TOOLCHAIN/clang.exe")"
  OUT_DIR="$(cygpath -m "$OUT_DIR")"
fi

if [[ ! -x "$CLANG" ]]; then
  echo "Compiler not found: $CLANG" >&2
  exit 1
fi

echo "Building $ABI -> $OUT_DIR/libclient.so"
(
  cd "$GO_DIR"
  MSYS2_ARG_CONV_EXCL='*' GOOS=android GOARCH="$GOARCH" GOARM=7 CGO_ENABLED=1 \
    CC="'$CLANG' --target=${CLANG_PREFIX}${API_LEVEL}" \
    go build -mod=readonly -trimpath -ldflags='-s -w -checklinkname=0 -extldflags=-Wl,-z,max-page-size=16384' -o "$OUT_DIR/libclient.so" .
)

echo "Done: $OUT_DIR/libclient.so"
