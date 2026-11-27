#!/bin/bash
# mogo-awg container entrypoint (one AWG node per container, host network).
#
# usage: entrypoint.sh <iface>
#   iface  interface name, config is /etc/amnezia/amneziawg/<iface>.conf ([Interface] only)
#
# No iptables rules are managed here. The agent manages the node's ingress, SNAT and
# 50090 REDIRECT rules on the host with the same iptables backend as the other node types
# (the host may use iptables-legacy, e.g. CentOS 7, which this image could not see).
set -euo pipefail

if [ $# -ne 1 ]; then
	echo "usage: $0 <iface>" >&2
	exit 2
fi
IFACE=$1

export WG_QUICK_USERSPACE_IMPLEMENTATION=amneziawg-go

log() { echo "mogo-awg[$IFACE]: $*"; }

on_term() {
	log "stopping"
	awg-quick down "$IFACE" || true
	exit 0
}
trap on_term TERM INT

# A crashed previous run can leave the interface behind (host network); bring it down first.
if ip link show "$IFACE" >/dev/null 2>&1; then
	log "interface $IFACE already exists, bringing it down first"
	awg-quick down "$IFACE" || ip link delete "$IFACE" || true
fi
awg-quick up "$IFACE"
log "up"

# Stay in the foreground; exit (and let docker restart us) if the interface disappears,
# i.e. the amneziawg-go process died.
while ip link show "$IFACE" >/dev/null 2>&1; do
	sleep 5 &
	wait $! || true
done
log "interface $IFACE is gone"
exit 1
