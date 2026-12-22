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
scp -O -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/dist/wg-share-helper" "$TARGET:/usr/local/bin/wg-share-helper"
scp -O -oHostKeyAlgorithms=+ssh-rsa \
    "$ROOT/toolchain/wg-share-helper.entitlements" "$TARGET:/usr/local/share/wg-config-portal-helper.entitlements"
# A changed /etc/pf.vpn.conf is kept as pf.vpn.conf.old.
ssh -oHostKeyAlgorithms=+ssh-rsa "$TARGET" 'set -e
if [ -e /etc/pf.vpn.conf ] && ! cmp -s /tmp/wg-tv-pf.vpn.conf /etc/pf.vpn.conf; then mv /etc/pf.vpn.conf /etc/pf.vpn.conf.old; fi
cp /tmp/wg-tv-pf.vpn.conf /etc/pf.vpn.conf
cp /tmp/wg-tv-vpn-gateway.sh /usr/local/bin/vpn-gateway.sh
rm -f /tmp/wg-tv-pf.vpn.conf /tmp/wg-tv-vpn-gateway.sh
cd /usr/local/bin
chown root:wheel wg-config-portal wg-config-portal-launcher wg-share-helper vpn-gateway.sh /etc/pf.vpn.conf
chmod 644 /etc/pf.vpn.conf
chmod 755 wg-config-portal wg-share-helper vpn-gateway.sh
/usr/bin/ldid -S wg-config-portal
/usr/bin/ldid -S wg-config-portal-launcher
/usr/bin/ldid -S/usr/local/share/wg-config-portal-helper.entitlements wg-share-helper
chmod 4755 wg-config-portal-launcher'

echo "Installed portal and app launcher. Opening the Apple TV appliance starts the portal."
echo "Manual start remains available with:"
echo "  ssh $TARGET '/usr/local/bin/wg-config-portal -listen :8765'"
