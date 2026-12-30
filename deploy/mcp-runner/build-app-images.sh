#!/usr/bin/env bash
# Copied to build-images.sh in the offline application update.
set -euo pipefail
export PATH="$PATH:/usr/local/bin"
cd "$(dirname -- "$0")"

fail() { echo "构建失败：$*" >&2; exit 1; }
[[ $# -le 2 ]] || fail "用法：bash build-images.sh [旧后端标签] [旧前端标签]"
sha256sum -c SHA256SUMS
tag=$(cat TAG)
backend=${1:-20261101-c0c150b}
frontend=${2:-$backend}
for value in "$tag" "$backend" "$frontend"; do
  [[ $value =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] || fail "镜像标签无效"
done
[[ $tag != "$backend" && $tag != "$frontend" ]] || fail "新标签不能复用基础镜像标签"
[[ $(docker version --format '{{.Server.Os}}/{{.Server.Arch}}') == linux/amd64 ]] || fail "需要 Linux amd64 Docker 引擎"

require_unused() {
  local tags
  if docker image inspect "$1" >/dev/null 2>&1; then fail "拒绝覆盖 $1，请使用全新标签"; fi
  tags=$(docker image ls --format '{{.Repository}}:{{.Tag}}') || fail "无法查询本地镜像"
  if grep -Fxq "$1" <<<"$tags"; then fail "拒绝覆盖 $1，请使用全新标签"; fi
}
for name in backend frontend; do
  image=capability-hub-$name
  base="$image:${!name}"
  os=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$base") || fail "本地缺少 $base"
  [[ $os == linux/amd64 ]] || fail "$base 不是 linux/amd64 镜像"
  require_unused "$image:$tag"
done

# Docker 26's local builder uses the daemon image store. No registry metadata,
# external Dockerfile frontend, dependency installation, or host mounts.
for name in backend frontend; do
  image=capability-hub-$name
  require_unused "$image:$tag"
  tar -C "$name" -cf - Dockerfile app.tar.gz | DOCKER_BUILDKIT=0 docker build \
    --pull=false --network=none --build-arg "BASE_IMAGE=$image:${!name}" -t "$image:$tag" -
  docker image inspect --format '{{.Id}} {{.Os}}/{{.Architecture}} {{.Config.User}}' "$image:$tag"
done
echo "已生成新镜像。未更改站点配置、执行迁移或启动服务。"
echo "BACKEND_IMAGE=capability-hub-backend:$tag"
echo "FRONTEND_IMAGE=capability-hub-frontend:$tag"
