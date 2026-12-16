# mogo-awg 镜像发版：CI 构建与推送

这个仓库同时跟踪两个远端，发版相关的操作都在 fork 上做。

| 远端 | 仓库 | 说明 |
|---|---|---|
| `origin` | `github.com/amnezia-vpn/amneziawg-go` | 上游，主分支 `master` |
| `mogo` | `github.com/MogoTechnology/amneziawg-go` | 我们的 fork，**GitHub 默认分支是 `yl/strip-outline-v3.1.20261116`** |

开发按 `yl/<topic>` 分支走，合进默认分支。发镜像不要求 tag 在默认分支上，见第 3 节。

## 1. CI 做什么

workflow：`.github/workflows/mogo-awg-image.yml`

- 用 `mogo/docker/Dockerfile` 构建 `linux/amd64` 镜像，上下文是仓库根目录；
- 镜像推到 `ghcr.io/mogotechnology/mogo-awg:<tag>`，包是公开的，服务器拉取不需要 `docker login`；
- 构建前检查 GHCR 上是否已有同名镜像，**已存在就失败退出**。所以一个 tag 对应一份固定内容，镜像有变化必须打新 tag。

## 2. tag 命名

```
v<上游版本>-mogo.<序号>        例：v3.1.20261116-mogo.3
```

CI 的正则是 `^v[0-9]+\.[0-9]+\.[0-9]+-mogo\.[0-9]+$`，不匹配的 tag 会被拒绝。序号只能往上加，不能重打。

## 3. 触发方式

### 方式 A：push tag（推荐，本次发版用这个）

推一个匹配 `v*-mogo.*` 的 tag 就会自动构建。**tag 所在的 commit 里必须包含这个 workflow 文件**，否则 GitHub 不会触发。

```bash
# 1. 在分支上提交改动
git switch -c yl/<topic>
git add -A && git commit

# 2. 确认这个镜像 tag 还没有人推过
docker manifest inspect ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3

# 3. 打 tag（annotated，写清楚这版改了什么）
git tag -a v3.1.20261116-mogo.3 -m "mogo.3: <一句话说明>"

# 4. 推分支和 tag
git push mogo yl/<topic>
git push mogo v3.1.20261116-mogo.3

# 5. 看进度：GitHub → Actions → mogo-awg-image
#    或者用 gh 在终端里等它跑完
gh run watch -R MogoTechnology/amneziawg-go $(gh run list -R MogoTechnology/amneziawg-go -w mogo-awg-image -L 1 --json databaseId -q '.[0].databaseId')

# 6. 构建成功后拉到本地，确认镜像能拉下来、架构正确
docker pull --platform linux/amd64 ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3
docker image inspect ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3 \
  --format '{{.Id}} {{.Os}}/{{.Architecture}} {{.Created}}'
```

第 6 步不需要 `docker login`（包是公开的）。如果这里报 401 或 `not found`，服务器上也一样拉不到，先排查再改 agent 配置。

### 方式 B：手动运行

GitHub → Actions → `mogo-awg-image` → Run workflow，填一个**已存在**的 tag。

适用场景：tag 是补打历史版本、或者自动触发没跑起来。前提是 workflow 文件已经在这个仓库的默认分支上（`workflow_dispatch` 只认默认分支上的定义）。

不用来重新构建同一份内容：镜像 tag 已存在时同样会失败。

## 4. 出镜像之后

### 4.1 让 agent 用新镜像

agent 解析镜像的优先级（`agent` 仓库 `internal/app/agent/vpn/awg/client.go`）：

1. `agent.yaml` 里的 `awg.image`；
2. 都没有时用 `vpn/awg.DefaultImage`（代码里写死的 tag）。

改 `DefaultImage` 要发 agent 版本；只给个别服务器换镜像时用 `agent.yaml`。

### 4.2 换了镜像之后容器会重建

`docker run` 的参数（含镜像）算成哈希写进容器标签 `mogo.awg.definition`。镜像变了，agent 每分钟的例行检查会发现定义不一致，先 `docker stop`（入口脚本把 `awgN` 关掉）再 `rm -f`，然后用新镜像 `docker run`，镜像本地没有会先 `docker pull`。槽位表不需要重建，客户端重连即可。

### 4.3 验证

```bash
docker ps --format '{{.Names}}\t{{.Image}}' | grep mogo-awg
docker exec <容器> awg show
```

## 5. 只在服务器 agent.yaml 里指定镜像

可以，适合单台机器临时换版本：

```yaml
awg:
  image: ghcr.io/mogotechnology/mogo-awg:v3.1.20261116-mogo.3
```

注意这几点：

- **改完要触发节点重新下发，或者重启 agent。** 配置有热加载（`viper.WatchConfig`），但镜像是在 `awg.NewClient` 构造时读进 `Client` 的，已经存在的 `Client` 不会跟着变。manager 重新下发节点（编辑/重新部署），或者 `systemctl restart agent`，才会用新值。
- **每台服务器都要单独改**，漏掉的机器、以后新部署的服务器仍然用 `DefaultImage` 里的旧 tag。
- **升级 agent 前先备份这个文件。** 发版包里如果带 `config/agent.yaml`，解压时会覆盖服务器上的配置，里面写的镜像就丢了。
- 配置路径默认是 `config/agent.yaml`，可用 `-c` 指定（`agent` 仓库 `cmd/agent/main.go`）。

## 6. 常见问题

| 现象 | 原因 |
|---|---|
| push tag 后 Actions 没动静 | tag 名不匹配 `v*-mogo.*`；或者 tag 的 commit 里没有 workflow 文件 |
| 手动 run 报找不到 workflow | 默认分支上没有 `mogo-awg-image.yml` |
| CI 失败 `already exists` | GHCR 已有同名镜像，换一个新 tag |
| 服务器 `docker pull` 401 | 镜像不是公开的，或组织把包设成了私有 |
| 容器还是旧镜像 | `agent.yaml` 改了但 `Client` 没重建；或者节点不在本机 |

## 7. 同步官方和 Hiddify 的更新

用 `scripts/mogo-sync.sh <官方tag> <序号> [hiddify提交]`。它在当前长期分支上依次合并官方 tag 和 `hiddify/v5`，保留已有修改，只生成本地分支和 tag，不推送。有冲突时会停下，解决并 `git add` 后重新执行同一条命令。

不要再从官方 tag 重新拉分支，否则会丢掉按需加载 peer、GRO 修复和 Hiddify 的修改。

`device/send.go` 的 `s4` 首包修复只保留官方的（`7a9b2d2`），不要同时留下 Hiddify 的（`561c4a5`）。

## 8. 发版记录

| tag | 内容 |
|---|---|
| `v3.1.20261116-mogo.1` | 去掉 outline/，移除 outline SDK 依赖 |
| `v3.1.20261116-mogo.2` | 服务端（fork）按需加载 peer，握手时建 peer，空闲后移除 |
| `v3.1.20261116-mogo.3` | 修复多 IP 服务器上回包源地址错误：拆分 GRO 合并包时丢了 IP_PKTINFO，sticky socket 失效，回包从主 IP 发出，客户端连非主 IP 时握手失败 |
| `v3.1.20261116-mogo.4` | 合并 Hiddify fork v5（`a2ae165`）：换用 `sagernet/gvisor`，新增 `<qi>` 标签、`Net.UpdateMTU`，修复 netstack 关闭竞态和 ping 读取，供 plato-go 打开 `with_awg`。服务端行为不变，agent 不需要升级镜像 |
