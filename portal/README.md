# Config upload portal

The portal receives the raw WireGuard config body at `POST /api/config`. On
Apple TV it validates the supported WireGuard fields and immediately returns
`202 Accepted` while applying peers through the WireGuard UAPI socket,
configuring interface addresses/MTU, and waiting up to 30 seconds for a
successful peer handshake. The page confirms upload to the server, then polls
token-protected `GET /api/state` for handshake success or failure. Only after a
successful handshake does the server store the exact body atomically with
mode `0600`. A temporary 1-second WireGuard keepalive initiates the handshake;
each peer's configured interval is restored immediately after verification.
No ping is used. Routes are derived from peer `AllowedIPs`; WireGuard endpoint
routes stay on the physical interface. In router mode, the Apple TV's Wi-Fi
default route stays in place and only explicit non-default `AllowedIPs`
prefixes are routed through WireGuard. Connected Wi-Fi/Ethernet networks keep
their direct routes. Routes are restored when the tunnel stops or a new config
replaces the active one.
After `utun0` receives an IP address, the portal runs
`/usr/local/bin/vpn-gateway.sh` once for that config apply. Install supplies
that script and `/etc/pf.vpn.conf` if those files do not already exist. The PF
rules use `en0` and `en1` by default; adjust them to match device interfaces.
Portal shutdown on interrupt, `SIGTERM`, `SIGHUP`, or `SIGQUIT` runs tunnel
cleanup before exit, restoring managed routes and stopping `wireguard-go`.
`SIGKILL` and power loss cannot run process cleanup.

The saved config is loaded and reapplied when the portal starts. Its default
path is `/var/mobile/Library/Preferences/WireGuardTV/wireguard.conf`; uploaded
config is saved only after a successful handshake. The Apple TV appliance shows
the pairing portal until a handshake succeeds, then displays WireGuard-go's
per-peer received/transmitted byte counters. WireGuard-go's UAPI does not
provide per-peer packet counters. The information page's delete button removes
the saved config and clears the active tunnel.
The information page's stop-tunnel action clears peers, addresses, and managed
routes while retaining the saved config; **Start tunnel** reapplies that saved
config and verifies a fresh handshake. **Restart connection** resets managed
routes and reapplies saved config without restarting the portal. On launch,
the portal reports `connecting` before serving status when a cached config is
being resumed, so the app checks tunnel state before showing the sign-in page.
The information page's router-mode switch is off by default. When enabled it
sets `net.inet.ip.forwarding=1` and restores the previous value when disabled,
the tunnel stops, the config is deleted, or the portal exits. It does not add
NAT. Client static routes should target only specific non-default prefixes
listed in WireGuard `AllowedIPs`; do not use the Apple TV as a default gateway.
The far-side peer needs a return route/`AllowedIPs` entry for those clients'
LAN subnet.

An optional DHCP server switch appears only while router mode is enabled. It
starts separately installed `/usr/sbin/dnsmasq` on the explicitly selected
interface from
`/var/mobile/Library/Preferences/WireGuardTV/dhcp-interface`. That wired
interface must already have static address `10.77.0.1/24`; leases use
`10.77.0.100`–`10.77.0.199`. The server offers neither a default gateway nor
DNS. Add client static routes only for specific WireGuard `AllowedIPs`
prefixes via `10.77.0.1`; other traffic is not sent through the Apple TV. The
Apple TV's upstream Wi-Fi DHCP client remains managed by iOS. This provides
routed Wi-Fi-to-Ethernet service, not a transparent bridge, NAT, or general
Internet gateway. Keep DHCP off unless the Ethernet segment is isolated from
other DHCP servers. See the repository's `HANDOFF.md` for manual
configuration and limitations.

The server makes a fresh pairing token at startup; QR URLs put that token in
the URL fragment. The page reads the fragment in the browser, then sends the
token in an Authorization header. QR decoding happens locally in the browser
with the bundled `jsQR` library. The pairing PNG is served on a separate
loopback-only listener at port `8766`; the standalone TV appliance renders it,
but LAN clients cannot fetch the token-bearing QR directly.

Uploads use unencrypted HTTP. Run only on a trusted LAN. The pairing token
prevents casual uploads but does not encrypt traffic or protect the config
from someone able to observe the Wi-Fi network.

## Apple TV install

Build and install:

```sh
./build-portal-armv7.sh
./install-portal.sh root@APPLE_TV_HOST
```

Start the server over SSH (it also starts `wireguard-go` on `utun0`):

```sh
ssh root@APPLE_TV_HOST '/usr/local/bin/wg-config-portal -listen :8765'
```

The process prints portal and QR endpoint addresses. Open the standalone Apple
TV pairing appliance and scan its QR. The phone and Apple TV must share a LAN.
The appliance can also start the installed portal automatically when opened.
Stop a manually started process with Ctrl-C in the SSH session; this stops the
tunnel and restores managed routes.

Default destination is
`/var/mobile/Library/Preferences/WireGuardTV/wireguard.conf`; override with
`-out`. Web files default to `/usr/local/share/wg-config-portal`; override with
`-web`. Use `-advertise` if automatic private IPv4 discovery selects wrong
interface.

## Local upload test with a `.conf` file

Run on the development Mac, serving only loopback:

```sh
cd portal
go run . -listen 127.0.0.1:8765 -advertise 127.0.0.1 -web web \
  -no-tunnel -show-local-token -out /tmp/wireguard-upload-test.conf
```

Use host Go (Go 1.14 or newer) for local `go run`; the ARMv7 Go 1.14.15
cross-toolchain is only for building the Apple TV binary. `-show-local-token`
is accepted only for loopback listeners and is for this local test only. Copy
token from the printed pairing URL. In a second terminal:

```sh
curl -i \
  -H 'Authorization: Bearer PASTE_TOKEN_HERE' \
  -H 'Content-Type: application/octet-stream' \
  --data-binary @/path/to/your/wireguard.conf \
  http://127.0.0.1:8765/api/config
cmp /path/to/your/wireguard.conf /tmp/wireguard-upload-test.conf
```

Or open `http://127.0.0.1:8765/` in a browser and upload the file or choose an
image of a WireGuard config QR. The file input may open the phone camera. With
`-no-tunnel`, this local test only checks raw file transfer; device mode applies
the config. `DNS` is accepted but not applied; command hooks are rejected.
Never use a real private key on an untrusted network.
