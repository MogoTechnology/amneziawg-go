# mogo-awg image

Server image for one AmneziaWG node per container: Mogo fork of amneziawg-go (slot table / on-demand peers) + amneziawg-tools `v3.1.20260812` + `entrypoint.sh`. Design: `plan/amnezia/AWG3.1-server-capacity.md` §4.2, §5.2, §5.3, §5.6.

Build from the repository root (version = fork tag):

```bash
docker build -f mogo/docker/Dockerfile -t mogo-awg:v3.1.20261116-mogo.2 .
```

Run (normally done by the agent):

```bash
docker run -d --name mogo-awg-<nodeID> \
  --network host --cap-add NET_ADMIN --device /dev/net/tun \
  --restart unless-stopped \
  -v /opt/mogo-awg/<nodeID>:/etc/amnezia/amneziawg \
  -e AWG_SLOT_TABLE=/etc/amnezia/amneziawg/slots.bin \
  -e AWG_SLOT_IDLE=10m \
  mogo-awg:<ver> <iface>
```

- `/etc/amnezia/amneziawg/<iface>.conf` holds only `[Interface]`; peers come from `slots.bin` on demand.
- `AWG_SLOT_TABLE` unset → upstream behavior (peers must be in the config). `AWG_SLOT_IDLE` (Go duration, default `10m`) must be larger than `reject_after_time`.
- The slot table is loaded once at start; after changing it, restart the container (no SIGHUP reload).
- The entrypoint only runs `awg-quick up/down` and exits when the interface disappears (so `--restart` brings it back). It manages **no iptables rules**: the agent adds the node's ingress / SNAT / 50090 REDIRECT rules on the host with the same iptables backend as the other node types.
- `LOG_LEVEL=error` (image default) keeps `Slot table stats: loaded=… created=… reclaimed=… ratelimited=…` (every 60 s) in `docker logs`.
