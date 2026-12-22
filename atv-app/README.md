# WireGuard TV appliance

The Apple TV 3 app for the WireGuard config portal, built with [FRKit](https://github.com/mcMineyC/FRKit)
(the submodule in `../FRKit`).

The app polls the portal's loopback API (`http://127.0.0.1:8766/state`) and shows what fits the state:

- **No configuration, or a failed attempt:** the pairing QR code. Scan it with a phone on the same Wi-Fi network and
  upload the WireGuard configuration. A handshake timeout shows a dialog.
- **Connected:** Stop Tunnel, Restart Connection, Router Mode, DHCP Server (only in router mode), Delete
  Configuration, and the bytes received and sent per peer. WireGuard-go's UAPI reports bytes, not packets.
- **Connecting:** with router mode on, Stop Tunnel ends the repeated attempts.
- **Stopped:** Start Tunnel, Router Mode and Delete Configuration. Stopping keeps the saved configuration.

Up and Down move, Select activates, Menu returns to the main menu. The app starts the portal when it isn't running,
through a setuid launcher that accepts no arguments or environment, because creating the tunnel requires root.

## Build and install

Needs the Xcode Command Line Tools and `ldid` (`brew install ldid`). The first build fetches the iOS 9.3 SDK.

```sh
make                        # build/WireGuardPairing.frappliance
make install IP=<apple tv>  # only the app; ../build-install-app.sh installs the portal and wireguard-go too
make log IP=<apple tv>
```

## Source

| File | Contents |
|---|---|
| `src/WGAppliance.m` | main-menu entry, start-up, theme, debug commands |
| `src/WGHome.m` | the screen |
| `src/WGPortal.m` | the portal's API and launcher |
| `src/WGWiFiHold.m` | router mode: keeps Wi-Fi on with a cable connected, starts the portal with the Apple TV |
