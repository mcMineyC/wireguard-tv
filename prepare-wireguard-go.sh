#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
WIREGUARD_DIR="$ROOT/wireguard-go"
EXPECTED_COMMIT="da19db415a588e72fb8b13e5b5aa0b97db7cc30b"
PATCHES="$ROOT/patches/wireguard-go-uapi-socket.patch $ROOT/patches/wireguard-go-neon.patch $ROOT/patches/wireguard-go-data-path.patch"

if [ ! -e "$WIREGUARD_DIR/.git" ]; then
    echo "Initialize the wireguard-go submodule." >&2
    exit 1
fi

ACTUAL_COMMIT="$(git -C "$WIREGUARD_DIR" rev-parse HEAD)"
if [ "$ACTUAL_COMMIT" != "$EXPECTED_COMMIT" ]; then
    echo "Unexpected wireguard-go revision: $ACTUAL_COMMIT" >&2
    echo "Expected: $EXPECTED_COMMIT" >&2
    exit 1
fi

for PATCH in $PATCHES; do
    NAME="$(basename "$PATCH")"
    if git -C "$WIREGUARD_DIR" apply --unidiff-zero --check "$PATCH" 2>/dev/null; then
        git -C "$WIREGUARD_DIR" apply --unidiff-zero "$PATCH"
    elif git -C "$WIREGUARD_DIR" apply --unidiff-zero --reverse --check "$PATCH" 2>/dev/null; then
        echo "$NAME already applied"
    else
        echo "wireguard-go has conflicting changes; refusing to apply $NAME" >&2
        exit 1
    fi
done

# The NEON cipher becomes a package of wireguard-go's module.
rm -rf "$WIREGUARD_DIR/chachapoly"
cp -R "$ROOT/neon/chachapoly" "$WIREGUARD_DIR/chachapoly"
