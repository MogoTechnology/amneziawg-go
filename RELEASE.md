# mogo-awg image releases: CI build and push

This repository tracks two remotes. Release operations are done on the fork.

| Remote | Repository | Notes |
|---|---|---|
| `origin` | `github.com/amnezia-vpn/amneziawg-go` | Upstream, main branch `master` |
| `mogo` | `github.com/MogoTechnology/amneziawg-go` | Our fork, **GitHub default branch is `yl/strip-outline-v3.1.20261116`** |

Development happens on `yl/<topic>` branches, which are merged into the default branch. Publishing an image does not require the tag to be on the default branch; see section 3.

## 1. What CI does

Workflow: `.github/workflows/mogo-awg-image.yml`

- Builds a `linux/amd64` image with `mogo/docker/Dockerfile`, with the repository root as the build context;
- Pushes the image to `ghcr.io/mogotechnology/mogo-awg:<tag>`. The package is public, so servers can pull it without `docker login`;
- Before building, checks whether an image with the same name already exists on GHCR and **fails if it does**. So one tag maps to one fixed content; if the image changes, a new tag must be created.

## 2. Tag naming

```
v<upstream version>-mogo.<number>        e.g. v3.1.20261116-mogo.3
```

The CI regex is `^v[0-9]+\.[0-9]+\.[0-9]+-mogo\.[0-9]+$`; tags that do not match are rejected. The number only ever goes up and a tag is never reused.

## 3. How to trigger

### Option A: push a tag (recommended, used for this release)

Pushing a tag matching `v*-mogo.*` triggers the build automatically. **The commit the tag points to must contain the workflow file**, otherwise GitHub will not trigger it.

```bash
# 1. Commit the changes on a branch
git switch -c yl/<topic>
git add -A && git commit

# 2. Confirm this image tag has not been pushed yet
docker manifest inspect ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3

# 3. Create the tag (annotated, describing what changed in this release)
git tag -a v3.1.20261116-mogo.3 -m "mogo.3: <one-line description>"

# 4. Push the branch and the tag
git push mogo yl/<topic>
git push mogo v3.1.20261116-mogo.3

# 5. Watch progress: GitHub -> Actions -> mogo-awg-image
#    or wait for it in the terminal with gh
gh run watch -R MogoTechnology/amneziawg-go $(gh run list -R MogoTechnology/amneziawg-go -w mogo-awg-image -L 1 --json databaseId -q '.[0].databaseId')

# 6. After the build succeeds, pull it locally to confirm it pulls and has the right architecture,
#    and export the local mogo.x image from Docker to a tar file
docker pull --platform linux/amd64 ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3
docker image inspect ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3 \
  --format '{{.Id}} {{.Os}}/{{.Architecture}} {{.Created}}'
docker save -o mogo-awg-v3.1.20261116-mogo.3.tar \
  ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3
```

Step 6 does not need `docker login` (the package is public). If it returns 401 or `not found`, the servers cannot pull it either; investigate before changing the agent configuration.

### Option B: manual run

GitHub -> Actions -> `mogo-awg-image` -> Run workflow, with an **existing** tag.

Use this when a tag was created retroactively or the automatic trigger did not run. The workflow file must already be on the repository's default branch (`workflow_dispatch` only recognizes the definition on the default branch).

Do not use it to rebuild the same content: it also fails when the image tag already exists.

## 4. After the image is built

### 4.1 Make the agent use the new image

The agent resolves the image in this priority order (`internal/app/agent/vpn/awg/client.go` in the `agent` repository):

1. `awg.image` in `agent.yaml`;
2. If neither is set, `vpn/awg.DefaultImage` (the tag hardcoded in the code).

Changing `DefaultImage` requires an agent release; use `agent.yaml` to switch the image on individual servers only.

### 4.2 Containers are recreated after the image changes

The `docker run` arguments (including the image) are hashed into the container label `mogo.awg.definition`. When the image changes, the agent's per-minute routine check finds the definition mismatch, runs `docker stop` (the entry script shuts down `awgN`), then `rm -f`, and starts the container again with the new image, pulling it first if it is not present locally. The slot table does not need to be rebuilt; clients just reconnect.

### 4.3 Verification

```bash
docker ps --format '{{.Names}}\t{{.Image}}' | grep mogo-awg
docker exec <container> awg show
```

## 5. Specify the image only in the server's agent.yaml

Yes, this is suitable for temporarily switching versions on a single machine:

```yaml
awg:
  image: ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3
```

Things to note:

- **Trigger a node re-deploy or restart the agent after the change.** The config is hot-reloaded (`viper.WatchConfig`), but the image is read into `Client` when `awg.NewClient` constructs it, so an existing `Client` does not pick up the change. Only when the manager re-deploys the node (edit / redeploy) or `systemctl restart agent` runs will the new value be used.
- **Every server must be changed individually.** Servers that are missed, and servers deployed later, keep using the old tag in `DefaultImage`.
- **Back up this file before upgrading the agent.** If the release package includes `config/agent.yaml`, extracting it overwrites the server's configuration and the image set there is lost.
- The default config path is `config/agent.yaml`, which can be overridden with `-c` (`cmd/agent/main.go` in the `agent` repository).

## 6. FAQ

| Symptom | Cause |
|---|---|
| Actions does nothing after pushing the tag | The tag name does not match `v*-mogo.*`, or the tagged commit does not contain the workflow file |
| Manual run reports workflow not found | The default branch does not have `mogo-awg-image.yml` |
| CI fails with `already exists` | An image with the same name already exists on GHCR; use a new tag |
| `docker pull` on the server returns 401 | The image is not public, or the organization made the package private |
| The container still runs the old image | `agent.yaml` was changed but `Client` was not rebuilt, or the node is not on this machine |

## 7. Syncing upstream and Hiddify updates

Use `scripts/mogo-sync.sh <upstream tag> <number> [hiddify commit]`. It merges the upstream tag and then `hiddify/v5` on the current long-lived branch, keeps existing changes, and only creates a local branch and tag without pushing. If a conflict stops it, resolve the conflict, `git add`, and rerun the same command.

Do not branch fresh from an upstream tag again, or the on-demand peer loading, the GRO fix, and the Hiddify changes will be lost.

For the `s4` first-packet fix in `device/send.go`, keep only upstream's version (`7a9b2d2`), not Hiddify's (`561c4a5`) as well.

## 8. Release log

| tag | Contents |
|---|---|
| `v3.1.20261116-mogo.1` | Removed outline/ and dropped the outline SDK dependency |
| `v3.1.20261116-mogo.2` | Server (fork) loads peers on demand: a peer is created on handshake and removed once idle |
| `v3.1.20261116-mogo.3` | Fixed the wrong reply source address on multi-IP servers: when splitting GRO-coalesced packets IP_PKTINFO was lost, the sticky socket stopped working, replies went out from the primary IP, and handshakes failed for clients connected to a non-primary IP |
| `v3.1.20261116-mogo.4` | Merged Hiddify fork v5 (`a2ae165`): switched to `sagernet/gvisor`, added the `<qi>` tag and `Net.UpdateMTU`, fixed the netstack close race and ping reads, so plato-go can enable `with_awg`. Server behavior is unchanged; the agent does not need to upgrade the image |
| `v3.1.20261221-mogo.5` | Upstream v3.1.20261221 (relay path) + hiddify `5ee75cd` (net.ErrClosed on closed binds, one handshake datagram per send, WARP refusal handling, 2 KiB queued-packet buffers); WARP-refusal handling is disabled on the server (slot table on) |
