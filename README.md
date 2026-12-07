# WireGuard TV

WireGuard client and phone-pairing portal for jailbroken Apple TV 3
(Apple TV Software 7.x, armv7). The appliance starts the local portal, accepts
a config from a phone, verifies a WireGuard handshake, and displays peer byte
counters from wireguard-go. Router mode can forward IPv4 traffic from other
LAN devices through the verified tunnel.

## Requirements

- macOS with Xcode command-line tools and `ldid`
- Go 1.14.15 (last Go release supporting `darwin/arm`)
- A locally obtained iPhoneOS 9.3 SDK at `vendor/iPhoneOS9.3.sdk`
- A jailbroken Apple TV 3 with `ldid` installed

The SDK is proprietary and intentionally excluded from this repository. Do not
commit it or device configuration files. The root `.gitignore` excludes SDKs,
Go toolchains, build output, configs, keys, and screenshots.

## Build manually

Clone with the pinned wireguard-go submodule:

```sh
git clone --recurse-submodules https://github.com/mcMineyC/wireguard-tv.git
cd wireguard-tv
```

Install Go 1.14.15 locally and set `GO_ROOT` to its installation directory.
Place the locally obtained SDK at `vendor/iPhoneOS9.3.sdk`. Then build:

```sh
GO_ROOT=/path/to/go-1.14.15 ./build-armv7.sh
GO_ROOT=/path/to/go-1.14.15 ./build-portal-armv7.sh
make -C atv-app
```

`build-armv7.sh` applies the small tracked patch that gives the wireguard-go
UAPI socket group access to the TV app. The upstream submodule remains pinned
to commit `da19db415a588e72fb8b13e5b5aa0b97db7cc30`.

To install portal/app directly over SSH:

```sh
./install-portal.sh root@APPLE_TV_HOST
make -C atv-app install HOST=root@APPLE_TV_HOST
```

To create a Debian package, stage the build on macOS and package it with
`dpkg-deb` on a Debian/Ubuntu host:

```sh
./stage-package.sh 1.0.0
dpkg-deb --build --root-owner-group dist/package-root \
  dist/wireguard-tv_1.0.0_iphoneos-arm.deb
```

Install on the Apple TV with its package manager or `dpkg -i`. Package
post-install signs binaries on-device with `/usr/bin/ldid`; `ldid` must already
be installed. The `.deb` installs the app, portal, launcher, WireGuard-Go, and
web assets.

## Router mode

Router mode is off by default and can only be enabled after handshake
verification. It enables IPv4 forwarding on the Apple TV; it does not add NAT,
DHCP, firewall rules, or a layer-2 bridge. Other devices need a static route
for the remote network through the Apple TV's LAN address. The remote
WireGuard peer must also route replies back to those devices' LAN subnet (for
example, include that subnet in its `AllowedIPs`). Configure routes only for
networks you control.

Example Linux client route:

```sh
sudo ip route add 10.20.0.0/16 via 192.168.1.50
```

Here `192.168.1.50` is the Apple TV's LAN address and `10.20.0.0/16` is a
network reachable through the WireGuard peer. Use equivalent static-route
settings on other client platforms. No-NAT routing requires a valid return
route; without it, replies will not reach the client.

## CI releases

Tag pushes matching `v*` build and publish a `.deb` GitHub release. The build
job requires a **self-hosted macOS runner** labeled `wireguardtv-sdk`, with
Xcode command-line tools, `ldid`, the ignored `vendor/iPhoneOS9.3.sdk`, and
permission to run workflows for this repository. This avoids publishing or
uploading Apple's SDK. GitHub-hosted runners do not include the old armv7 SDK.

```sh
git tag v1.0.0
git push origin v1.0.0
```

See [HANDOFF.md](HANDOFF.md) for implementation and verification notes.
