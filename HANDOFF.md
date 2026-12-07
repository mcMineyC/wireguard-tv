# WireGuard for Apple TV 3

## Status

- Installed Go 1.15.15 in `./go-1.15.15`. Source `./env.sh` to activate it.
- Go 1.15.15 cannot compile this target: Go 1.15 removed the `darwin/arm` port, including 32-bit iOS. Go 1.14.15 is installed alongside it and is the last release supporting ARMv7.
- Pinned `wireguard-go` to upstream snapshot commit `da19db415a588e72fb8b13e5b5aa0b97db7cc30b` (2020-11-18; module declares Go 1.13), avoiding newer standard-library APIs and module requirements.
- `./build-armv7.sh` builds `./dist/wireguard-go-armv7` against the supplied iPhoneOS 9.3 SDK with iOS 8.0 minimum, matching Apple TV Software 7.x. `IOS_SDK` can override SDK location. The build uses `GOOS=darwin GOARCH=arm GOARM=7` and Go 1.14.15.
- After copying binary to device, sign it there with `/usr/bin/ldid -S /usr/local/bin/wireguard-go`. Host-side `ldid` signature was killed by this Apple TV; device-side signing made it executable.
- WireGuard's Darwin TUN implementation uses Apple's `utun` control socket. The supplied release uses UAPI over a Unix socket at `/var/run/wireguard/<interface>.sock`.
- Installed executable: `/usr/local/bin/wireguard-go`.
- For a custom app running under a non-root account, set `WG_UAPI_SOCKET_GID` to that account's numeric group ID when launching `wireguard-go`. This changes UAPI socket group and mode to `0660`; unset variable preserves upstream's root-only socket permissions. On this Apple TV, `mobile` has GID `501`. App can configure peers through WireGuard UAPI.

## Progress / verification

- [x] Go 1.15.15 installed; archive SHA-256 verified against go.dev release metadata.
- [x] Go 1.14.15 installed for ARMv7; `go tool dist list` includes `darwin/arm`.
- [x] Confirmed Go 1.15.15 lacks `darwin/arm`; direct build attempt returns `unsupported GOOS/GOARCH pair darwin/arm`.
- [x] Cross-compiled ARMv7 executable; `file` reports Mach-O `arm_v7`, and `otool` confirms iPhoneOS minimum 8.0.
- [x] `go test -ldflags='-linkmode=external' ./ipc` passes with Go 1.15.15.
- [x] Installed device-signed binary; `--version` reports `wireguard-go v0.0.20201118` on device.
- [x] On-device smoke test created `utun0`; UAPI socket had mode `0660` and GID `501`; a `mobile`-user UAPI probe returned `errno=0`.
- [x] Stopped test process and confirmed no WireGuard process, UAPI socket, or utun interface remained.
- [ ] Tunnel traffic not tested; no peer configuration was supplied.

No device credentials, tokens, or IP addresses belong in this handoff or `env.sh`.

## Phone config upload portal

- `portal/` contains a standalone Go 1.14-compatible upload service and phone-friendly page. The page uploads config file bytes raw to `POST /api/config`; QR codes containing config text are decoded client-side with bundled `jsQR`.
- Server generates random pairing token and PNG QR URL at startup. Token stays in URL fragment until page JavaScript moves it to an Authorization header. Config is parsed in memory; upload returns immediately while WireGuard UAPI applies it and verifies a handshake. The page confirms upload to the server, then polls token-protected status. Only a verified config is stored atomically with mode `0600`; failed apply/resume clears the tunnel and deletes the cached config.
- Device mode starts `wireguard-go` on `utun0`; applies `Address`/`MTU` and peer settings, derives network and default routes from peer `AllowedIPs`, and pins WireGuard endpoint routes to the physical interface. It verifies a successful UAPI peer handshake within 30 seconds using a temporary 1-second WireGuard keepalive, then restores each configured interval. No ping is used. Managed routes are restored when the tunnel stops or config changes. IPv4 masks are passed to `ifconfig` in hexadecimal because iOS 9.3 rejects dotted `/32` masks as `ffffffff: bad value`; `0xffffffff` was verified on-device. `DNS` is accepted but ignored; command hooks are rejected.
- The raw uploaded config is cached at `/var/mobile/Library/Preferences/WireGuardTV/wireguard.conf` (mode `0600`) and reapplied on portal startup. It is parsed in memory and never logged or printed.
- ARMv7 binary is installed at `/usr/local/bin/wg-config-portal`; static page and local QR decoder are at `/usr/local/share/wg-config-portal`. Start with `/usr/local/bin/wg-config-portal -listen :8765`; `install-portal.sh` redeploys binary/assets and signs binary on device.
- Earlier portal/app and fixed-command setuid root launcher are installed. That installed app predates router mode, red styling, and home-screen icon changes. App previously opened to “Waiting for config…”. Previous cached config was removed; verified absent without reading contents. No routes through `utun0` were present at that deployment. Portal exit via interrupt, SIGTERM, SIGHUP, or SIGQUIT runs deferred route/tunnel cleanup; SIGKILL and power loss cannot run cleanup. UAPI exposes per-peer byte counters, not packet counts. Go race tests, portal JavaScript syntax check, ARMv7 portal build, and Apple TV app build passed before the current router changes.
- A prior portal deployment attempted startup resume, moved the default route to the tunnel, then made SSH from this Mac's separate subnet unreachable before startup logs, route state, or refreshed QR could be captured. This deployment used the main address after alternate-address SSH timeout; app launch and portal startup verified.
- [x] SSH access restored, latest portal/app installed, old cached config removed, and WireGuard Setup opened to pairing portal.
- [ ] After a real config upload, verify successful handshake, UAPI byte counters, tunnel stop preserving config, delete-config behavior, and route cleanup with active tunnel.
- `portal/README.md` explains local `.conf` test and `curl` upload.
- [ ] Complete real config upload and handshake/statistics test after user submits a real config.

## Router mode and publishing

- Router-mode UI is on the connected information page, off by default. Local
  loopback API enables IPv4 forwarding only after a verified handshake. Stop,
  delete, replacement config, handshake failure, and portal shutdown disable
  it. `/var/run/wg-config-portal.router-state` journals the previous sysctl
  value so startup can recover after an unclean exit.
- Forwarding is not NAT or a bridge. Devices need static routes through the
  Apple TV's LAN address; the far-side WireGuard peer must accept and return
  traffic for the devices' LAN subnet. Validate on a controlled network.
- The appliance home-screen label is “WireGuard TV”; its red-background icon
  uses only the official WireGuard snake mark, with localized bundle-name
  strings included in the `.frappliance`. App UI uses a red theme.
- The root repository pins `wireguard-go` as a submodule and applies
  `patches/wireguard-go-uapi-socket.patch` at build time. Keep the upstream
  commit pinned and preserve the patch; do not commit local modifications to
  the nested repository itself.
- `README.md` documents manual builds, package installation, router routes,
  and release requirements. `.gitignore` excludes the local SDK, toolchains,
  generated builds, configs, key files, and the QR screenshot.
- Tag release workflow builds on a self-hosted macOS runner labeled
  `wireguardtv-sdk`, which must have the proprietary SDK at
  `vendor/iPhoneOS9.3.sdk`; package assembly and GitHub release run on Ubuntu.
  The SDK is never uploaded. Push a `v*` tag to create a `.deb` release.
- Build outputs are regenerated by `./build-armv7.sh`,
  `./build-portal-armv7.sh`, and `make -C atv-app`. `./stage-package.sh VERSION`
  assembles the install tree; package it with `dpkg-deb` on Linux.
