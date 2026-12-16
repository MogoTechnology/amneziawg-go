#!/usr/bin/env bash
# mogo-sync.sh —— 在 fork 的长期分支上依次合并官方 tag 和 Hiddify 的 fork
#
# fork 现在带三类修改，同步时都要保留：
#   - Mogo：移除 outline/（去掉 outline SDK、quic-go、go-yaml 依赖）、按需加载 peer、GRO 源地址修复
#   - Hiddify（hiddify/amneziawg-go v5）：sagernet/gvisor、<qi> 标签、Net.UpdateMTU、netstack 关闭竞态等
#   - 官方：每个版本的更新
# 所以必须用 merge，不能再从官方 tag 重新拉分支，否则会丢掉前两类修改。
#
# 用法（在 fork 仓库根目录、长期分支的最新提交上执行）：
#   scripts/mogo-sync.sh <官方tag> <序号n> [hiddify提交或分支，默认 <hiddify远程>/v5]
#   例：scripts/mogo-sync.sh v3.1.20261116 5
# 结果：本地分支 yl/sync-<tag>-mogo.<n>，本地 tag <tag>-mogo.<n>。不会推送。
#
# 合并有冲突时脚本会停下并列出文件：解决并 git add 后，重新执行同一条命令即可继续。
# 已经合并过的提交会自动跳过。
#
# 远程按 URL 识别，缺少时先添加：
#   git remote add upstream https://github.com/amnezia-vpn/amneziawg-go.git
#   git remote add hiddify  https://github.com/hiddify/amneziawg-go.git
# 可选环境变量：
#   MOGO_COMMIT_TRAILER   追加到 commit message 末尾的一段文字（例如 Co-Authored-By 行）
#   GOPROXY               go mod tidy 用的代理（实测 https://goproxy.cn,direct 可用）
set -euo pipefail

USAGE="用法: mogo-sync.sh <官方tag> <n> [hiddify提交或分支]"
TAG=${1:?$USAGE}
N=${2:?$USAGE}
NEWTAG="$TAG-mogo.$N"
BRANCH="yl/sync-$NEWTAG"

die() {
	echo "$*" >&2
	exit 1
}

# remote_of <owner>：按 URL 找 <owner>/amneziawg-go 对应的远程名
remote_of() {
	git remote -v | awk -v o="[/:]$1/amneziawg-go(\\\\.git)?\$" '$3 == "(fetch)" && $2 ~ o { print $1; exit }'
}

merging() { git rev-parse -q --verify MERGE_HEAD >/dev/null; }

# finish_merge <说明>：整理依赖、过门禁、测试，然后提交当前合并
finish_merge() {
	# outline/ 已经移除，官方或 Hiddify 再改它时一律保持删除
	git rm -r -q -f --ignore-unmatch outline
	rm -rf outline

	# go.sum 由 go mod tidy 重新生成，冲突时先取我们的版本
	if [ -n "$(git ls-files -u -- go.sum)" ]; then
		git checkout --ours -- go.sum
		git add go.sum
	fi

	local unmerged
	unmerged=$(git diff --name-only --diff-filter=U)
	if [ -n "$unmerged" ]; then
		echo "以下文件有冲突，解决并 git add 后重新执行同一条命令：" >&2
		echo "$unmerged" >&2
		exit 1
	fi

	GOWORK=off go mod tidy
	check_tree
	GOWORK=off go build ./...
	# 不跑 go vet：上游代码本身在 Windows 下有 vet 告警，和同步无关
	GOWORK=off go test -short -count=1 ./device/... ./conn/... ./tun/... ./ratelimiter/... ./replay/...

	git add -A
	local msg="$1"
	if [ -n "${MOGO_COMMIT_TRAILER:-}" ]; then
		msg="$msg

$MOGO_COMMIT_TRAILER"
	fi
	git commit -q -m "$msg"
}

# check_tree：门禁，确认 fork 的修改没有在合并中丢失
check_tree() {
	if grep -nE 'getoutline|quic-go|go-yaml' go.mod; then
		die "go.mod 里仍有 outline 相关依赖"
	fi
	if grep -n 'gvisor.dev/gvisor' go.mod; then
		die "go.mod 里仍有 gvisor.dev/gvisor，应统一使用 github.com/sagernet/gvisor"
	fi
	[ -f main_slottable.go ] || die "缺少 main_slottable.go：按需加载 peer 的修改丢失"
	grep -rq 'func (net \*Net) UpdateMTU' tun/netstack || die "缺少 Net.UpdateMTU：Hiddify 的修改丢失"
}

# merge_ref <提交> <说明>
merge_ref() {
	if git merge-base --is-ancestor "$1" HEAD; then
		echo "跳过 $2：已经合并过"
		return
	fi
	# 有冲突时 git merge 返回非 0，由 finish_merge 判断能否自动处理
	git merge --no-commit --no-ff "$1" || merging || die "合并 $2 失败"
	finish_merge "Merge $2"
}

UPSTREAM=$(remote_of amnezia-vpn)
HIDDIFY=$(remote_of hiddify)
[ -n "$UPSTREAM" ] || die "缺少官方远程：git remote add upstream https://github.com/amnezia-vpn/amneziawg-go.git"
[ -n "$HIDDIFY" ] || die "缺少 Hiddify 远程：git remote add hiddify https://github.com/hiddify/amneziawg-go.git"

if git rev-parse -q --verify "refs/tags/$NEWTAG" >/dev/null; then
	die "tag $NEWTAG 已存在，换一个序号"
fi

if merging; then
	# 上次停在冲突处：继续完成那次合并
	[ "$(git branch --show-current)" = "$BRANCH" ] || die "当前有未完成的合并，但不在分支 $BRANCH 上"
	finish_merge "Merge $(git rev-parse --short MERGE_HEAD) for $NEWTAG"
elif [ -n "$(git status --porcelain)" ]; then
	die "工作区不干净，先提交或 stash"
fi

git fetch "$UPSTREAM" "refs/tags/$TAG:refs/tags/$TAG"
git fetch --no-tags "$HIDDIFY"
HIDDIFY_REF=$(git rev-parse -q --verify "${3:-$HIDDIFY/v5}^{commit}") || die "找不到 Hiddify 提交 ${3:-$HIDDIFY/v5}"

if [ "$(git branch --show-current)" != "$BRANCH" ]; then
	check_tree # 必须从带有全部修改的长期分支开始
	git switch -c "$BRANCH"
fi

merge_ref "$TAG^{commit}" "upstream $TAG"
# 提交说明里写明 Hiddify 的提交号，方便下次同步时对照
merge_ref "$HIDDIFY_REF" "hiddify/amneziawg-go $(git rev-parse --short "$HIDDIFY_REF")"

git tag -a "$NEWTAG" -m "mogo.$N: upstream $TAG + hiddify $(git rev-parse --short "$HIDDIFY_REF")"

echo
echo "完成：分支 $BRANCH，tag $NEWTAG"
echo "合并后请人工检查 device/send.go：s4 首包修复只保留官方的，不要同时留下 Hiddify 的。"
echo "确认无误后推送：git push <fork远程> $BRANCH $NEWTAG（推送 tag 会触发 CI 构建镜像）"
