# WireGuard Setup BackRow appliance

This is a separate Apple TV 3 `.frappliance` for pairing a phone with the
WireGuard config portal. It has no Jellyfin API, account, or model dependency.
The appliance is named “WireGuard TV” and includes a bundled home-screen icon
and localized display name. Its icon uses only the official WireGuard snake
mark, without wordmark text, on a red background; the app UI uses a red theme.
The screen fetches the portal's current pairing QR from
`http://127.0.0.1:8766/pairing.png`. With no verified connection it shows the
pairing portal; after a WireGuard handshake it shows peer received/transmitted
byte counters, a stop-tunnel button, a router-mode switch, and a
delete-configuration button. Stop
clears the active WireGuard tunnel while retaining the saved config; delete
removes the saved config and returns to pairing. Left/Right selects an
information-page action and Select activates it. A handshake timeout displays
a failure dialog. WireGuard-go's UAPI reports bytes, not per-peer packet
counts. Select, Left, or Right refreshes the QR while on the portal; if the
portal is not running yet, the screen shows a retry message.

The phone must be on the same Wi-Fi network. Scan the QR with its camera, open
the pairing page, and upload the WireGuard configuration from the phone. The
appliance starts the local portal on first open when its status endpoint is
unavailable. The installer deploys a fixed-command root launcher because
creating the tunnel requires root; the launcher accepts no caller-supplied
arguments or environment.

## Build

Requires the copied Apple TV iOS 9.3 SDK at `../vendor/iPhoneOS9.3.sdk`,
Xcode command-line tools, and `ldid`. From this directory:

```sh
make
```

The result is `build/WireGuardPairing.frappliance`, compiled for armv7 with an
iOS 8.0 minimum and ad-hoc signed. All source, BackRow declarations, and SDK required to build this appliance live
in this workspace; it has no JellyfinTV runtime or source dependency.

## Install

After reviewing the build, install to the distinct
`/Applications/AppleTV.app/Appliances/WireGuardPairing.frappliance` location:

```sh
make install HOST=root@<apple-tv-host>
```

The script uses the current SSH configuration/credentials and does not store a
host, password, or device configuration. It replaces only this appliance's
bundle and restarts the Apple TV UI; it leaves other appliances untouched.
