#!/bin/sh
set -eu

sysctl -w net.inet.ip.forwarding=1
pfctl -f /etc/pf.vpn.conf
pfctl -e
