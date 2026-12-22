#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
GO_ROOT="${GO_ROOT:-$ROOT/go-1.14.15}"
OUTPUT="$ROOT/dist/wg-config-portal-armv7"
LAUNCHER="$ROOT/dist/wg-config-portal-launcher"

if [ ! -x "$GO_ROOT/bin/go" ]; then
    echo "Go 1.14.15 is missing; required for darwin/arm." >&2
    exit 1
fi

mkdir -p "$ROOT/dist"
cd "$ROOT/portal"
GOROOT="$GO_ROOT" \
PATH="$GO_ROOT/bin:$PATH" \
GOOS=darwin \
GOARCH=arm \
GOARM=7 \
CGO_ENABLED=1 \
CC="$ROOT/toolchain/clang-ios-armv7" \
"$GO_ROOT/bin/go" build \
    -a \
    -trimpath \
    -ldflags="-linkmode=external -extld=$ROOT/toolchain/clang-ios-armv7" \
    -o "$OUTPUT" .

"$ROOT/toolchain/clang-ios-armv7" -Os -Wall -Wextra \
    "$ROOT/toolchain/wg-config-portal-launcher.c" -o "$LAUNCHER"

HELPER="$ROOT/dist/wg-share-helper"
"$ROOT/toolchain/clang-ios-armv7" -Os -Wall -Wextra -framework CoreFoundation \
    "$ROOT/toolchain/wg-share-helper.c" -o "$HELPER"

echo "Built $OUTPUT, $LAUNCHER and $HELPER"
