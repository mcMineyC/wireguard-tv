# WireGuard TV

WireGuard client and phone-pairing portal for jailbroken Apple TV 3
(Apple TV Software 7.x, armv7). The appliance starts the local portal, accepts
a config from a phone, verifies a WireGuard handshake, and displays peer byte
counters from wireguard-go. Saved tunnels can be stopped or restarted from
the app. Router mode shares the tunnel with devices on the Ethernet port.

## Requirements

- macOS with Xcode command-line tools and `ldid`
- Go 1.14.15 (last Go release supporting `darwin/arm`)
- The iPhoneOS 9.3 SDK, which `FRKit/tools/setup-sdk.sh` fetches into `FRKit/vendor/sdk`
- A jailbroken Apple TV 3 with `ldid` installed

The SDK is proprietary and intentionally excluded from this repository. Do not
commit it or device configuration files. The root `.gitignore` excludes SDKs,
Go toolchains, build output, configs, keys, and screenshots.

## Build manually

The app is built with [FRKit](https://github.com/mcMineyC/FRKit), a submodule in `FRKit/`. Clone with the submodules:

```sh
git clone --recurse-submodules https://github.com/mcMineyC/wireguard-tv.git
cd wireguard-tv
FRKit/tools/setup-sdk.sh
```

Install Go 1.14.15 locally and set `GO_ROOT` to its installation directory. Then build:

```sh
GO_ROOT=/path/to/go-1.14.15 ./build-armv7.sh
GO_ROOT=/path/to/go-1.14.15 ./build-portal-armv7.sh
make -C atv-app
```

`build-armv7.sh` applies three tracked patches to wireguard-go: one gives
its UAPI socket group access to the TV app, one encrypts data packets with
OpenSSL's NEON code (`neon/chachapoly`, Apache License 2.0), and one moves
packets in C instead of Go. `docs/performance.md` has the reasons and numbers. The upstream submodule remains pinned
to commit `da19db415a588e72fb8b13e5b5aa0b97db7cc30`.

To install portal/app directly over SSH:

```sh
GO_ROOT=/path/to/go-1.14.15 ./build-install-app.sh root@APPLE_TV_HOST
```

The script builds WireGuard-Go, portal, and app, installs and signs the
WireGuard-Go binary, then installs the portal and app over SSH. `GO_ROOT` is
optional when Go 1.14.15 is at `./go-1.14.15`.

To build everything and pack it as `out/WireGuardTV_1.0.0.deb`:

```sh
GO_ROOT=/path/to/go-1.14.15 packaging/build-deb.sh 1.0.0
```

Install on the Apple TV with its package manager or `dpkg -i`. The package
needs `ldid`, which signs the binaries on the device. The `.deb` installs the app, portal,
launcher, WireGuard-Go, and web assets.

## Router mode

The Apple TV stays on Wi-Fi and routes whatever is on its Ethernet port through the tunnel:

1. Upload a config and connect.
2. Turn on **Router Mode**. This also starts the DHCP server; it can be switched off separately.
3. Connect a computer, or a switch with several devices, to the Ethernet port. Clients set to DHCP need no set-up.

Clients get `10.77.0.100`-`10.77.0.199`, the Apple TV (`10.77.0.1`) as gateway, and the config's `DNS` servers
(`1.1.1.1` if it has none). `AllowedIPs` decides what they reach; with `0.0.0.0/0` that is everything. The WireGuard
server sees only the Apple TV's tunnel address (NAT), so it needs no route back to the clients. IPv4 only.

- Clients have no connection while the tunnel is down. Their traffic never goes out over Wi-Fi directly.
- Router mode is remembered. It starts again with the Apple TV and keeps trying until the tunnel connects.
- Don't connect the port to a network that has its own DHCP server.
- `10.77.0.0/24` must not be in use on the Wi-Fi or VPN side.

[HANDOFF.md](HANDOFF.md) has the details.

## CI releases

Pushing a version tag runs `.github/workflows/release.yml` on a GitHub-hosted macOS runner. It tests the portal, builds
the `.deb` and attaches it to a GitHub release. A suffix (`v1.0.0-beta1`) makes it a prerelease. The SDK is fetched
during the build and is not published.

```sh
git tag v1.0.0
git push origin v1.0.0
```

See [HANDOFF.md](HANDOFF.md) for implementation and verification notes.
