#!/bin/sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
TARGET="${1:-}"

if [ -z "$TARGET" ]; then
    echo "usage: $0 root@<apple-tv-host>" >&2
    exit 2
fi

sh "$ROOT/FRKit/tools/setup-sdk.sh"
GO_ROOT="${GO_ROOT:-$ROOT/go-1.14.15}"
export GO_ROOT

ssh_device() {
    ssh -o HostKeyAlgorithms=+ssh-rsa \
        -o PubkeyAcceptedAlgorithms=+ssh-rsa \
        -o KexAlgorithms=+diffie-hellman-group1-sha1,diffie-hellman-group14-sha1 \
        "$@"
}

scp_device() {
    scp -O -o HostKeyAlgorithms=+ssh-rsa \
        -o PubkeyAcceptedAlgorithms=+ssh-rsa \
        -o KexAlgorithms=+diffie-hellman-group1-sha1,diffie-hellman-group14-sha1 \
        "$@"
}
echo "Building and installing app for Apple TV on $TARGET"
"$ROOT/build-armv7.sh"
echo "Building and installing portal for Apple TV on $TARGET"
"$ROOT/build-portal-armv7.sh"
echo "Installing wireguard-go for Apple TV on $TARGET"
make -C "$ROOT/atv-app"
ssh_device "$TARGET" 'mkdir -p /usr/local/bin'
scp_device "$ROOT/dist/wireguard-go-armv7" "$TARGET:/usr/local/bin/wireguard-go"
ssh_device "$TARGET" \
    'chown root:wheel /usr/local/bin/wireguard-go && chmod 755 /usr/local/bin/wireguard-go && /usr/bin/ldid -S /usr/local/bin/wireguard-go'
"$ROOT/install-portal.sh" "$TARGET"
make -C "$ROOT/atv-app" install IP="${TARGET#*@}"
