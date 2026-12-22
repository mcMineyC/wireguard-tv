# WireGuard TV appliance, built with FRKit (the submodule in ../FRKit; after a clone: git submodule update --init).
#
#   make                     build/WireGuardPairing.frappliance (the first build fetches the iOS 9.3 SDK)
#   make install IP=...      copy the appliance to the Apple TV, set its icon, restart the UI
#   make uninstall IP=...    remove it
#   make log IP=...          follow the app log (/var/mobile/Library/Logs/WireGuardPairing.log)
#
# This installs only the app. The portal and wireguard-go come from ../build-install-app.sh or the .deb.

NAME  := WireGuardPairing
KEY   := com.wireguardtv.appliance.pairing
FRKIT ?= ../FRKit

include $(FRKIT)/appliance.mk
