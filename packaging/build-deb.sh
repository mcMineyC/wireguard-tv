#!/bin/bash
# Build everything and pack it as one .deb: the app, the config portal with its launcher, and wireguard-go.
# Also needs Go 1.14.15: at ./go-1.14.15, or wherever GO_ROOT says.
#   packaging/build-deb.sh <version>      e.g. 1.2.0 or v1.2.0-beta1  -> out/WireGuardTV_<version>.deb
# Needs macOS with Xcode or its Command Line Tools, and ldid (brew install ldid). Fetches the iOS SDK if missing.
# Install on the Apple TV:  dpkg -i WireGuardTV_<version>.deb      Remove:  dpkg -r com.mcMineyC.wireguard-tv
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT="$PWD"
V="${1:-}"; V="${V#v}"
[[ "$V" =~ ^[0-9]+(\.[0-9]+)*(-[A-Za-z0-9.]+)?$ ]] || { echo "usage: $0 <version>, like 1.2.0 or 1.2.0-beta1" >&2; exit 1; }
DEB_VERSION="${V/-/~}"                 # "~" sorts before the final release in dpkg

W="$ROOT/out/deb"; S="$W/root"; C="$W/control"
rm -rf "$W"; mkdir -p "$S" "$C"

sh FRKit/tools/setup-sdk.sh
./build-armv7.sh
./build-portal-armv7.sh
make -C atv-app

A="$S/Applications/AppleTV.app"; KEY=com.wireguardtv.appliance.pairing
APP="$A/Appliances/WireGuardPairing.frappliance"
BIN="$S/usr/local/bin"
mkdir -p "$A/Appliances" "$BIN" "$S/usr/local/share/wg-config-portal" "$S/etc"
cp -R atv-app/build/WireGuardPairing.frappliance "$A/Appliances/"
for k in CFBundleVersion CFBundleShortVersionString; do
  /usr/libexec/PlistBuddy -c "Set :$k ${V%%-*}" "$APP/Info.plist"
done
cp atv-app/Resources/AppIcon.png "$A/$KEY@720p.png"
cp atv-app/Resources/AppIcon.png "$A/$KEY@1080p.png"
cp dist/wireguard-go-armv7 "$BIN/wireguard-go"
cp dist/wg-config-portal-armv7 "$BIN/wg-config-portal"
cp dist/wg-config-portal-launcher "$BIN/"           # postinst makes it setuid root
cp dist/wg-share-helper packaging/vpn-gateway.sh "$BIN/"
cp toolchain/wg-share-helper.entitlements "$S/usr/local/share/wg-config-portal-helper.entitlements"
cp neon/chachapoly/LICENSE "$S/usr/local/share/wg-config-portal-openssl-license.txt"   # for the NEON code in wireguard-go
cp packaging/pf.vpn.conf "$S/etc/"
cp -R portal/web/. "$S/usr/local/share/wg-config-portal/"

find "$S" -type d -exec chmod 755 {} +
find "$S" -type f -exec chmod 644 {} +
chmod 755 "$APP/WireGuardPairing" "$BIN"/*

sed -e "s/@VERSION@/$DEB_VERSION/" -e "s/@SIZE@/$(du -sk "$S" | cut -f1)/" packaging/control > "$C/control"
for f in postinst prerm postrm; do install -m 755 "packaging/$f" "$C/$f"; done
cp packaging/conffiles "$C/"
chmod 644 "$C/control" "$C/conffiles"

# A .deb is an ar archive of these three members, in this order. gzip: the box has dpkg 1.18.
pack() { COPYFILE_DISABLE=1 tar --format ustar --uid 0 --gid 0 --uname root --gname wheel -C "$1" -czf "$2" .; }
pack "$C" "$W/control.tar.gz"
pack "$S" "$W/data.tar.gz"
echo 2.0 > "$W/debian-binary"
OUT="$ROOT/out/WireGuardTV_$V.deb"
rm -f "$OUT"
(cd "$W" && ar -qcS "$OUT" debian-binary control.tar.gz data.tar.gz)
echo "built $OUT"
