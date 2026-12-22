#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
TARGET="${1:-}"

if [ -z "$TARGET" ]; then
    echo "usage: $0 user@apple-tv" >&2
    exit 2
fi
if [ ! -x "$ROOT/dist/wg-config-portal-armv7" ] ||
   [ ! -x "$ROOT/dist/wg-config-portal-launcher" ]; then
    echo "Build first: ./build-portal-armv7.sh" >&2
    exit 1
fi

ssh -oHostKeyAlgorithms=+ssh-rsa "$TARGET" \
    'mkdir -p /usr/local/bin /usr/local/share/wg-config-portal'
scp -O -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/packaging/pf.vpn.conf" "$TARGET:/tmp/wg-tv-pf.vpn.conf"
scp -O -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/packaging/vpn-gateway.sh" "$TARGET:/tmp/wg-tv-vpn-gateway.sh"
scp -O -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/dist/wg-config-portal-armv7" "$TARGET:/usr/local/bin/wg-config-portal"
scp -O -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/dist/wg-config-portal-launcher" "$TARGET:/usr/local/bin/wg-config-portal-launcher"
scp -O -r -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/portal/web/." "$TARGET:/usr/local/share/wg-config-portal/"
ssh -oHostKeyAlgorithms=+ssh-rsa "$TARGET" \
    'if [ ! -e /etc/pf.vpn.conf ]; then cp /tmp/wg-tv-pf.vpn.conf /etc/pf.vpn.conf && chmod 644 /etc/pf.vpn.conf; fi && if [ ! -e /usr/local/bin/vpn-gateway.sh ]; then cp /tmp/wg-tv-vpn-gateway.sh /usr/local/bin/vpn-gateway.sh; fi && rm -f /tmp/wg-tv-pf.vpn.conf /tmp/wg-tv-vpn-gateway.sh && chown root:wheel /usr/local/bin/wg-config-portal /usr/local/bin/wg-config-portal-launcher /usr/local/bin/vpn-gateway.sh && chmod 755 /usr/local/bin/wg-config-portal /usr/local/bin/vpn-gateway.sh && /usr/bin/ldid -S /usr/local/bin/wg-config-portal && /usr/bin/ldid -S /usr/local/bin/wg-config-portal-launcher && chmod 4755 /usr/local/bin/wg-config-portal-launcher'

echo "Installed portal and app launcher. Opening the Apple TV appliance starts the portal."
echo "Manual start remains available with:"
echo "  ssh $TARGET '/usr/local/bin/wg-config-portal -listen :8765'"
