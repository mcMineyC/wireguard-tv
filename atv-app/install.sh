#!/bin/sh
set -eu

HOST="${1:-}"
if [ -z "$HOST" ]; then
    echo "usage: $0 root@<apple-tv-host>" >&2
    exit 1
fi

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
SRC="$ROOT/build/WireGuardPairing.frappliance"
DEST=/Applications/AppleTV.app/Appliances

if [ ! -d "$SRC" ]; then
    echo "Build atv-app first; missing $SRC" >&2
    exit 1
fi

REMOTE_CMD="/bin/sh -c 'set -e; mkdir -p \"$DEST\"; rm -rf \"$DEST/WireGuardPairing.frappliance\"; tar -C \"$DEST\" -xf -; chown -R root:wheel \"$DEST/WireGuardPairing.frappliance\"; /usr/bin/ldid -S \"$DEST/WireGuardPairing.frappliance/WireGuardPairing\"; killall AppleTV 2>/dev/null || true'"

tar -C "$ROOT/build" -cf - WireGuardPairing.frappliance |
    ssh -o HostKeyAlgorithms=+ssh-rsa \
        -o PubkeyAcceptedAlgorithms=+ssh-rsa \
        -o KexAlgorithms=+diffie-hellman-group1-sha1,diffie-hellman-group14-sha1 \
        "$HOST" "$REMOTE_CMD"

echo "Installed WireGuardPairing.frappliance; the Apple TV UI should restart."
