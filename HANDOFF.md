# WireGuard for Apple TV 3

## Status

- Installed Go 1.15.15 in `./go-1.15.15`. Source `./env.sh` to activate it.
- Go 1.15.15 cannot compile this target: Go 1.15 removed the `darwin/arm` port, including 32-bit iOS. Go 1.14.15 is installed alongside it and is the last release supporting ARMv7.
- Pinned `wireguard-go` to upstream snapshot commit `da19db415a588e72fb8b13e5b5aa0b97db7cc30b` (2020-11-18; module declares Go 1.13), avoiding newer standard-library APIs and module requirements.
- `./build-armv7.sh` builds `./dist/wireguard-go-armv7` against the iPhoneOS 9.3 SDK in `FRKit/vendor/sdk` (`FRKit/tools/setup-sdk.sh` fetches it) with iOS 8.0 minimum, matching Apple TV Software 7.x. `IOS_SDK` can override SDK location. The build uses `GOOS=darwin GOARCH=arm GOARM=7` and Go 1.14.15.
- The Apple TV answers on its Wi-Fi address (also from other networks), on 10.77.0.1 from the cable, and on its tunnel address. The first needs a second default route scoped to the uplink, which the portal adds (`addUplinkScopedDefault`).
- Data packets use OpenSSL's NEON ChaCha20-Poly1305 (`neon/chachapoly`) and go through a loop in C instead of Go (`pump_arm.c`, `patches/wireguard-go-data-path.patch`). wireguard-go is built with `-tags ios`, so the portal caps the tunnel MTU at 1668. Measurements, limits and how to measure: `docs/performance.md`.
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
- Server generates random pairing token and PNG QR URL at startup. Token stays in URL fragment until page JavaScript moves it to an Authorization header. Config is parsed in memory; upload returns immediately while WireGuard UAPI applies it and verifies a handshake. The page confirms upload to the server, then polls token-protected status. Only a verified config is stored atomically with mode `0600`; a failed upload clears the tunnel and deletes the cached config. A failed resume keeps it, because the network may only be down.
- Device mode starts `wireguard-go` on `utun0`; applies `Address`/`MTU` and peer settings, derives routes from peer `AllowedIPs`, and pins WireGuard endpoint routes to the physical interface. It verifies a successful UAPI peer handshake within 30 seconds using a temporary 1-second WireGuard keepalive, then restores each configured interval. No ping is used. Managed routes are restored when the tunnel stops or config changes. IPv4 masks are passed to `ifconfig` in hexadecimal because iOS 9.3 rejects dotted `/32` masks as `ffffffff: bad value`; `0xffffffff` was verified on-device. `DNS` is only passed on to router-mode clients; command hooks are rejected.
- The raw uploaded config is cached at `/var/mobile/Library/Preferences/WireGuardTV/wireguard.conf` (mode `0600`) and reapplied on portal startup. It is parsed in memory and never logged or printed.
- ARMv7 binary is installed at `/usr/local/bin/wg-config-portal`; static page and local QR decoder are at `/usr/local/share/wg-config-portal`. Start with `/usr/local/bin/wg-config-portal -listen :8765`; `install-portal.sh` redeploys binary/assets and signs binary on device.
- Earlier portal/app and fixed-command setuid root launcher are installed. That installed app predates router mode, DHCP control, red styling, and home-screen icon changes. App previously opened to “Waiting for config…”. Previous cached config was removed; verified absent without reading contents. No routes through `utun0` were present at that deployment. Portal exit via interrupt, SIGTERM, SIGHUP, or SIGQUIT runs deferred route/tunnel cleanup; SIGKILL and power loss cannot run cleanup. UAPI exposes per-peer byte counters, not packet counts.
- A prior portal deployment attempted startup resume, moved the default route to the tunnel, then made SSH from this Mac's separate subnet unreachable before startup logs, route state, or refreshed QR could be captured. This deployment used the main address after alternate-address SSH timeout; app launch and portal startup verified.
- [x] SSH access restored, latest portal/app installed, old cached config removed, and WireGuard Setup opened to pairing portal.
- [ ] After a real config upload, verify successful handshake, UAPI byte counters, tunnel stop preserving config, delete-config behavior, and route cleanup with active tunnel.
- `portal/README.md` explains local `.conf` test and `curl` upload.
- [ ] Complete real config upload and handshake/statistics test after user submits a real config.

## Router mode and publishing

- Router mode: Wi-Fi (`en1`) is the uplink, clients are on Ethernet (`en0`). The parts:
  - `portal/router.go`: forwarding (with a journal in `/var/run/wg-config-portal.router-state`, so that a start after
    a crash can undo it), NAT, the helper, and the remembered choice in
    `/var/mobile/Library/Preferences/WireGuardTV-router`. That file is outside the `WireGuardTV` folder because the
    app, running as `mobile`, checks for it.
  - `packaging/vpn-gateway.sh` and `/etc/pf.vpn.conf`: NAT onto `utun0`, and a rule that blocks client traffic on Wi-Fi.
  - `toolchain/wg-share-helper.c`: gives `en0` the address `10.77.0.1` by replacing the service's IPv4 set-up in
    configd's dynamic store (the saved preferences don't change), and rejoins the saved Wi-Fi network when it is off.
    It needs the `com.apple.wifi.manager-access` entitlement, or wifid ignores it.
  - `atv-app/src/WGWiFiHold.m`: AppleTV.app turns Wi-Fi off when Ethernet gets a link, with
    `+[BRAirportManager setAirportEnabled:]`. This keeps it on while router mode is wanted. It also starts the portal
    with the Apple TV UI.
  - `portal/dhcp.go`: runs `/usr/libexec/bootpd`, the DHCP server iOS brings along, while `en0` has its address.
    Its config is `/Library/Preferences/SystemConfiguration/bootpd.plist`; one without our marker is left alone.
- Router mode doesn't change the tunnel's routes: with `0.0.0.0/0` the Apple TV's own traffic uses the tunnel too.
  When Wi-Fi rejoins, the system takes the default route back; the portal checks every 10 seconds and reconnects.
- Stopping the tunnel suspends router mode, starting it brings it back. With router mode on, a failed connection is
  tried again until it works or **Stop Tunnel** is chosen.
- The launcher appends the portal's output to `/var/log/wg-config-portal.log`.

- The appliance home-screen label is “WireGuard TV”; its red-background icon
  uses only the official WireGuard snake mark, with localized bundle-name
  strings included in the `.frappliance`. App UI uses a red theme.
- The root repository pins `wireguard-go` as a submodule and applies
  `wireguard-go-uapi-socket`, `wireguard-go-neon` and `wireguard-go-data-path` from
  `patches/` at build time. Keep the upstream commit pinned and preserve the patches; do not commit local modifications to
  the nested repository itself.
- `README.md` documents manual builds, package installation, router routes,
  and release requirements. `.gitignore` excludes the local SDK, toolchains,
  generated builds, configs, key files, and the QR screenshot.
- `.github/workflows/release.yml` builds on a GitHub-hosted macOS runner and attaches
  `WireGuardTV_<version>.deb` to a release when a `v*` tag is pushed. Go 1.14.15 has
  no arm64 build for macOS, so it runs under Rosetta there.
- The app (`atv-app/`) is built with FRKit, the submodule in `FRKit/`. `WGHome` is its
  only screen, an `FRKListScreen` that shows rows for the portal's state; `WGPortal`
  is the loopback API. The bundle name (`WireGuardPairing`) and key
  (`com.wireguardtv.appliance.pairing`) are those of the earlier app, so installing
  replaces it. On the Apple TV, the FRKit version was
  checked with the demo states only (2026-12-21), not with a live portal or tunnel. To look at each
  state without a tunnel: `FRKit/tools/drive.sh <ip> WireGuardPairing out.jpg 'demo connected' 'wait 1' snap`
  (or `stopped`, `connecting`, `failed`, `unconfigured`).
- Build outputs are regenerated by `./build-armv7.sh`,
  `./build-portal-armv7.sh`, and `make -C atv-app`. `packaging/build-deb.sh VERSION`
  runs all three and packs `out/WireGuardTV_VERSION.deb` on macOS.
- `./build-install-app.sh root@APPLE_TV_HOST` builds WireGuard-Go, portal, and
  app, then installs/signs all three over SSH. Set `GO_ROOT` to a Go 1.14.15
  installation if it is not at `./go-1.14.15`. The `.deb` depends on
  `ldid`, which signs the installed binaries.
