#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
VERSION="${1:-}"
STAGE="$ROOT/dist/package-root"
APP_SOURCE="$ROOT/atv-app/build/WireGuardPairing.frappliance"

if [ -z "$VERSION" ]; then
    echo "usage: $0 VERSION" >&2
    exit 2
fi
case "$VERSION" in
    [0-9]*) ;;
    *)
        echo "version must start with a digit: $VERSION" >&2
        exit 2
        ;;
esac
case "$VERSION" in
    *[!0-9A-Za-z.+:~-]*)
        echo "invalid Debian package version: $VERSION" >&2
        exit 2
        ;;
esac

for file in \
    "$ROOT/dist/wireguard-go-armv7" \
    "$ROOT/dist/wg-config-portal-armv7" \
    "$ROOT/dist/wg-config-portal-launcher" \
    "$APP_SOURCE/WireGuardPairing" \
    "$APP_SOURCE/Info.plist" \
    "$APP_SOURCE/AppIcon.png" \
    "$ROOT/portal/web/index.html" \
    "$ROOT/portal/web/vendor/jsQR.js" \
    "$ROOT/portal/web/vendor/jsQR-LICENSE.txt" \
    "$ROOT/packaging/pf.vpn.conf" \
    "$ROOT/packaging/vpn-gateway.sh"
do
    if [ ! -f "$file" ]; then
        echo "missing build input: $file" >&2
        exit 1
    fi
done

if [ -e "$STAGE" ]; then
    rm -rf "$STAGE"
fi
mkdir -p \
    "$STAGE/DEBIAN" \
    "$STAGE/usr/local/bin" \
    "$STAGE/usr/local/share/wg-config-portal" \
    "$STAGE/etc" \
    "$STAGE/Applications/AppleTV.app/Appliances"
cp "$ROOT/dist/wireguard-go-armv7" "$STAGE/usr/local/bin/wireguard-go"
cp "$ROOT/dist/wg-config-portal-armv7" "$STAGE/usr/local/bin/wg-config-portal"
cp "$ROOT/dist/wg-config-portal-launcher" "$STAGE/usr/local/bin/wg-config-portal-launcher"
cp "$ROOT/packaging/vpn-gateway.sh" "$STAGE/usr/local/bin/vpn-gateway.sh"
cp -R "$ROOT/portal/web/." "$STAGE/usr/local/share/wg-config-portal/"
cp "$ROOT/packaging/pf.vpn.conf" "$STAGE/etc/pf.vpn.conf"
cp -R "$APP_SOURCE" \
    "$STAGE/Applications/AppleTV.app/Appliances/WireGuardPairing.frappliance"
sed "s/@VERSION@/$VERSION/" "$ROOT/packaging/control" > "$STAGE/DEBIAN/control"
cp "$ROOT/packaging/postinst" "$STAGE/DEBIAN/postinst"
cp "$ROOT/packaging/conffiles" "$STAGE/DEBIAN/conffiles"
chmod 755 "$STAGE/DEBIAN/postinst"
chmod 755 \
    "$STAGE/usr/local/bin/wireguard-go" \
    "$STAGE/usr/local/bin/wg-config-portal" \
    "$STAGE/usr/local/bin/wg-config-portal-launcher" \
    "$STAGE/usr/local/bin/vpn-gateway.sh" \
    "$STAGE/Applications/AppleTV.app/Appliances/WireGuardPairing.frappliance/WireGuardPairing"

echo "Staged Debian package root at $STAGE"
