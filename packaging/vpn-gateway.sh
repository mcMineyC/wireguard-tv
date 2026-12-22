#!/bin/sh
# Router mode's NAT. The portal runs this as root: vpn-gateway.sh start|stop
case "$1" in
start)
    pfctl -f /etc/pf.vpn.conf || exit 1
    pfctl -e 2>/dev/null
    pfctl -s info 2>/dev/null | grep -q 'Status: Enabled' ;;
stop)
    pfctl -d 2>/dev/null
    pfctl -F all 2>/dev/null
    exit 0 ;;
*)
    echo "usage: $0 start|stop" >&2; exit 2 ;;
esac
