#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
WIREGUARD_DIR="$ROOT/wireguard-go"
EXPECTED_COMMIT="da19db415a588e72fb8b13e5b5aa0b97db7cc30b"
GO_ROOT="${GO_ROOT:-$ROOT/go-1.14.15}"
OUTPUT="$ROOT/dist/wireguard-go-armv7"

"$ROOT/prepare-wireguard-go.sh"

if [ ! -x "$GO_ROOT/bin/go" ]; then
    echo "Go 1.14.15 is missing; required for darwin/arm." >&2
    exit 1
fi

ACTUAL_COMMIT="$(git -C "$WIREGUARD_DIR" rev-parse HEAD)"
if [ "$ACTUAL_COMMIT" != "$EXPECTED_COMMIT" ]; then
    echo "Unexpected wireguard-go revision: $ACTUAL_COMMIT" >&2
    echo "Expected: $EXPECTED_COMMIT" >&2
    exit 1
fi

mkdir -p "$ROOT/dist"
# The ios tag selects wireguard-go's small, reused packet buffers (1700 bytes) instead of new 64 KB ones.
cd "$WIREGUARD_DIR"
GOROOT="$GO_ROOT" \
PATH="$GO_ROOT/bin:$PATH" \
GOOS=darwin \
GOARCH=arm \
GOARM=7 \
CGO_ENABLED=1 \
CC="$ROOT/toolchain/clang-ios-armv7" \
"$GO_ROOT/bin/go" build \
    -a \
    -tags ios \
    -trimpath \
    -ldflags="-linkmode=external -extld=$ROOT/toolchain/clang-ios-armv7" \
    -o "$OUTPUT" .

echo "Built $OUTPUT"
