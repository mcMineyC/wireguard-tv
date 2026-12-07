#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
WIREGUARD_DIR="$ROOT/wireguard-go"
EXPECTED_COMMIT="da19db415a588e72fb8b13e5b5aa0b97db7cc30b"
PATCH="$ROOT/patches/wireguard-go-uapi-socket.patch"

if [ ! -e "$WIREGUARD_DIR/.git" ] || [ ! -f "$PATCH" ]; then
    echo "Initialize the wireguard-go submodule and keep the tracked patch available." >&2
    exit 1
fi

ACTUAL_COMMIT="$(git -C "$WIREGUARD_DIR" rev-parse HEAD)"
if [ "$ACTUAL_COMMIT" != "$EXPECTED_COMMIT" ]; then
    echo "Unexpected wireguard-go revision: $ACTUAL_COMMIT" >&2
    echo "Expected: $EXPECTED_COMMIT" >&2
    exit 1
fi

if git -C "$WIREGUARD_DIR" apply --unidiff-zero --check "$PATCH" 2>/dev/null; then
    git -C "$WIREGUARD_DIR" apply --unidiff-zero "$PATCH"
elif git -C "$WIREGUARD_DIR" apply --unidiff-zero --reverse --check "$PATCH" 2>/dev/null; then
    echo "wireguard-go UAPI patch already applied"
else
    echo "wireguard-go has conflicting changes; refusing to apply patch" >&2
    exit 1
fi
