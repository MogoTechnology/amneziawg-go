# mogo-awg image

Server image for one AmneziaWG node per container: Mogo fork of amneziawg-go (slot table / on-demand peers) + amneziawg-tools `v3.1.20260812` + `entrypoint.sh`. Design: `plan/amnezia/AWG3.1-server-capacity.md` §4.2, §5.2, §5.3, §5.6.

Published image (version = fork tag): `ghcr.io/mogotechnology/mogo-awg:<fork tag>`, e.g. `ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.2`. This is the agent's default image (`vpn/awg.DefaultImage`).

CI (`.github/workflows/mogo-awg-image.yml`) builds and pushes it:
- on pushing a fork tag `v*-mogo.N`;
- or manually (Actions → mogo-awg-image → Run workflow, input an existing tag), for tags created before the workflow existed. A manual run needs the workflow on the default branch.

An existing image tag is never overwritten; to change the image, make a new fork tag and bump the agent's `DefaultImage`. The package must be **public** so AWG servers can pull without `docker login` (GitHub → org Packages → mogo-awg → Package settings → Change visibility).

Local build from the repository root:

```bash
docker build -f mogo/docker/Dockerfile -t ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.2 .
```

Run (normally done by the agent):

```bash
docker run -d --name mogo-awg-<nodeID> \
  --network host --cap-add NET_ADMIN --device /dev/net/tun \
  --restart unless-stopped \
  --mount type=bind,src=/opt/mogo-awg/<nodeID>,dst=/etc/amnezia/amneziawg,readonly \
  -e AWG_SLOT_TABLE=/etc/amnezia/amneziawg/slots.bin \
  -e AWG_SLOT_IDLE=10m0s \
  ghcr.io/mogotechnology/mogo-awg:<ver> <iface>
```

- `/etc/amnezia/amneziawg/<iface>.conf` holds only `[Interface]`; peers come from `slots.bin` on demand.
- `AWG_SLOT_TABLE` unset → upstream behavior (peers must be in the config). `AWG_SLOT_IDLE` (Go duration, default `10m`) must be larger than `reject_after_time`.
- The slot table is loaded once at start; after changing it, restart the container (no SIGHUP reload).
- The entrypoint only runs `awg-quick up/down` and exits when the interface disappears (so `--restart` brings it back). It manages **no iptables rules**: the agent adds the node's ingress / SNAT / 50090 REDIRECT rules on the host with the same iptables backend as the other node types.
- `LOG_LEVEL=error` (image default) keeps `Slot table stats: loaded=… created=… reclaimed=… ratelimited=…` (every 60 s) in `docker logs`.
