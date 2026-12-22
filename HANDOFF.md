# WireGuard for Apple TV 3

## Status

- Installed Go 1.15.15 in `./go-1.15.15`. Source `./env.sh` to activate it.
- Go 1.15.15 cannot compile this target: Go 1.15 removed the `darwin/arm` port, including 32-bit iOS. Go 1.14.15 is installed alongside it and is the last release supporting ARMv7.
- Pinned `wireguard-go` to upstream snapshot commit `da19db415a588e72fb8b13e5b5aa0b97db7cc30b` (2020-11-18; module declares Go 1.13), avoiding newer standard-library APIs and module requirements.
- `./build-armv7.sh` builds `./dist/wireguard-go-armv7` against the iPhoneOS 9.3 SDK in `FRKit/vendor/sdk` (`FRKit/tools/setup-sdk.sh` fetches it) with iOS 8.0 minimum, matching Apple TV Software 7.x. `IOS_SDK` can override SDK location. The build uses `GOOS=darwin GOARCH=arm GOARM=7` and Go 1.14.15.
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
- Device mode starts `wireguard-go` on `utun0`; applies `Address`/`MTU` and peer settings, derives routes from peer `AllowedIPs`, and pins WireGuard endpoint routes to the physical interface. Router mode preserves Wi-Fi's default route and installs only explicit non-default `AllowedIPs` prefixes through `utun0`; local Wi-Fi/Ethernet networks stay directly connected. A default `AllowedIPs` entry is not forwarded through the TV in router mode. It verifies a successful UAPI peer handshake within 30 seconds using a temporary 1-second WireGuard keepalive, then restores each configured interval. No ping is used. Managed routes are restored when the tunnel stops or config changes. IPv4 masks are passed to `ifconfig` in hexadecimal because iOS 9.3 rejects dotted `/32` masks as `ffffffff: bad value`; `0xffffffff` was verified on-device. `DNS` is accepted but ignored; command hooks are rejected.
- The raw uploaded config is cached at `/var/mobile/Library/Preferences/WireGuardTV/wireguard.conf` (mode `0600`) and reapplied on portal startup. It is parsed in memory and never logged or printed.
- ARMv7 binary is installed at `/usr/local/bin/wg-config-portal`; static page and local QR decoder are at `/usr/local/share/wg-config-portal`. Start with `/usr/local/bin/wg-config-portal -listen :8765`; `install-portal.sh` redeploys binary/assets and signs binary on device.
- Earlier portal/app and fixed-command setuid root launcher are installed. That installed app predates router mode, DHCP control, red styling, and home-screen icon changes. App previously opened to “Waiting for config…”. Previous cached config was removed; verified absent without reading contents. No routes through `utun0` were present at that deployment. Portal exit via interrupt, SIGTERM, SIGHUP, or SIGQUIT runs deferred route/tunnel cleanup; SIGKILL and power loss cannot run cleanup. UAPI exposes per-peer byte counters, not packet counts.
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
  value so startup can recover after an unclean exit. Router mode changes the
  tunnel routes before enabling forwarding, preserving the Apple TV's Wi-Fi
  default route and routing only explicit, non-default `AllowedIPs` prefixes
  through `utun0`. Connected Wi-Fi/Ethernet networks remain local.
- Forwarding is not NAT or a bridge. Devices need static routes through the
  Apple TV's LAN address for specific subnets listed in WireGuard
  `AllowedIPs`; the far-side peer must accept and return traffic for the
  devices' LAN subnet. Do not configure the Apple TV as a client default
  gateway. The DHCP server intentionally omits the router option, so ordinary
  Internet traffic does not fall back through the Apple TV.
- The information page has a **Restart connection** action; it resets managed
  WireGuard routes and reapplies the saved config without restarting the
  portal. Router mode and its DHCP service are restored after a verified
  handshake.
- The information page's DHCP server switch is visible only while router mode
  is enabled. It is off by default and starts `/usr/sbin/dnsmasq` only on the
  manually selected interface in
  `/var/mobile/Library/Preferences/WireGuardTV/dhcp-interface`. The selected
  interface must already have static address `10.77.0.1/24`; the server leases
  `10.77.0.100`–`10.77.0.199`, but does not offer a default gateway or DNS.
  Configure static client routes for only the desired `AllowedIPs` prefixes
  via `10.77.0.1`. Stop, delete, config replacement/failure, router-off, and
  graceful portal shutdown stop the server. `dnsmasq` is not bundled or
  installed by the package.
- Current DHCP/router/start/restart-tunnel changes pass `cd portal && go test -race ./...`,
  `./build-portal-armv7.sh`, `make -C atv-app`, and
  `packaging/build-deb.sh 1.0.0` on the development Mac. They are not yet installed
  or network-tested on the Apple TV; verify real Ethernet DHCP leases,
  simultaneous Wi-Fi/Ethernet operation, and routed WireGuard traffic before
  relying on the setup.
- A stopped tunnel retains its verified config. The information page's **Start
  tunnel** action reapplies it and waits for a new handshake; `/tunnel/start`
  returns `202` while connecting. Portal startup now sets status to `connecting`
  before opening its status listener when a valid cached config is found. The
  app begins on a neutral “Checking saved configuration…” screen, fetches state
  before requesting a pairing QR, and shows sign-in only when config is absent
  or a failed attempt returns to setup.
- The Apple TV's Wi-Fi DHCP client remains managed by iOS. The switch controls
  DHCP service on a wired client-side interface; it does not switch the ATV's
  Wi-Fi client into server mode, bridge Wi-Fi and Ethernet, or provide NAT.
  Verify this Apple TV can keep Wi-Fi and Ethernet active simultaneously
  before relying on this topology.

### Manual Wi-Fi-upstream / Ethernet-client setup

This configures routed Wi-Fi-to-Ethernet service, not a transparent bridge.
Keep DHCP server mode off until the Ethernet segment is isolated and ready.

1. Connect the Apple TV to the upstream Wi-Fi network normally. iOS obtains its
   upstream address and gateway using its built-in DHCP client; no portal
   setting is needed for that side.
2. Connect Ethernet to an isolated switch or directly to the intended client.
   Identify interfaces on the Apple TV with `ifconfig -l` and inspect likely
   `en*` devices using `ifconfig enX`. Confirm which interface is Ethernet and
   link-up; interface names vary by device/setup. Never select `utun0` or the
   Wi-Fi interface.
3. Assign the dedicated Ethernet address (replace `enX` with the confirmed
   wired interface):

   ```sh
   ifconfig enX inet 10.77.0.1 netmask 255.255.255.0 up
   ```

   This runtime setting may not survive reboot. Ensure `10.77.0.0/24` does not
   overlap the upstream LAN or any WireGuard-routed network.
4. Install `dnsmasq` separately using the package source available on the
   jailbroken Apple TV. The app expects the executable at
   `/usr/sbin/dnsmasq`; verify it exists and is executable.
5. Tell the portal which interface to serve by writing only its interface name
   to the configuration file:

   ```sh
   mkdir -p /var/mobile/Library/Preferences/WireGuardTV
   printf '%s\n' enX > /var/mobile/Library/Preferences/WireGuardTV/dhcp-interface
   chmod 600 /var/mobile/Library/Preferences/WireGuardTV/dhcp-interface
   ```

6. Establish and verify the WireGuard handshake in the app. Enable **Router
   mode**, then enable **DHCP server**. DHCP remains off otherwise. Do not
   enable this on a LAN that already has another DHCP server; dnsmasq serves
   only the explicitly selected interface and range.
7. Clients on Ethernet receive `10.77.0.100`–`10.77.0.199` without a default
   gateway. On each client, add a static route only for a specific VPN network
   listed in the tunnel's peer `AllowedIPs`, using `10.77.0.1` as next hop.
   Example Linux route: `ip route add 192.168.40.0/24 via 10.77.0.1`. The Apple
   TV routes that prefix through WireGuard and keeps its own default route on
   Wi-Fi. Configure the remote peer's return route/`AllowedIPs` to include
   `10.77.0.0/24`. Do not add a default route via the Apple TV; other
   destinations must not be sent through it.
8. Disable **DHCP server** before disconnecting/reassigning the wired
   interface. Turning off router mode, stopping/deleting the tunnel, replacing
   config, or gracefully stopping the portal also stops dnsmasq.

If Wi-Fi and Ethernet cannot remain active together on this Apple TV, this
topology cannot provide Wi-Fi uplink. Do not describe it as a bridge or assume
that turning on DHCP creates one.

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
  `ldid`, which signs the installed binaries. It only suggests `dnsmasq` (optional DHCP
  server): the Apple TV's package sources do not have it.
