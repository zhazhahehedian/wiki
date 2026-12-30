#!/usr/bin/env bash
# Run on the Linux amd64 build workstation, without Docker or a package download.
set -euo pipefail

fail() { echo "打包失败：$*" >&2; exit 1; }
reuse=""
if [[ ${1:-} == --reuse-frontend ]]; then
  [[ -d ${2:-} ]] || fail "请指定本轮已构建的完整应用更新包目录"
  reuse=$(realpath -e -- "$2")
  shift 2
fi
[[ $# -ge 1 && $# -le 2 ]] || fail "用法：bash package-app.sh [--reuse-frontend 本轮前一版目录] 全新输出目录 [新镜像标签]"
[[ $(uname -sm) == 'Linux x86_64' ]] || fail "请使用 Linux amd64 工具链"
here=$(cd "$(dirname -- "$0")" && pwd -P)
repo=$(cd "$here/../.." && pwd -P)
tag=${2:-"$(date -u +%Y%m%dT%H%M%SZ)-app"}
[[ $tag =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] || fail "镜像标签无效"
[[ -n $1 && ! -e $1 && ! -L $1 ]] || fail "请提供尚不存在的输出目录"
out=$(realpath -m -- "$1")
case "$out/" in
  "$repo/frontend/"*|"$repo/backend/"*|"$repo/deploy/offline/"*) fail "请在应用源码和旧部署目录外输出" ;;
esac

work=$(mktemp -d /tmp/capability-hub-app.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
stage=$work/package
source_ui=$work/frontend
ui=$work/web
mkdir -p "$stage/backend" "$stage/frontend" "$work/bin" "$work/home" "$source_ui" "$ui"

echo "== 编译 linux/amd64 server 和 migrate"
(
  cd "$repo/backend"
  export CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 GOTOOLCHAIN=local GOWORK=off
  export GOPROXY=off GONOPROXY=none GOFLAGS='' GOTELEMETRY=off
  go build -mod=readonly -buildvcs=false -trimpath -ldflags='-s -w' -o "$work/bin/" ./cmd/server ./cmd/migrate
)
tar -C "$work/bin" --owner=0 --group=0 --mode='u+rwX,go+rX,go-w' -czf "$stage/backend/app.tar.gz" server migrate

if [[ -n $reuse ]]; then
  echo "== 核验并复用已完成的本轮前端"
  (cd "$reuse" && grep -Exq '^[0-9a-f]{64}  frontend/app\.tar\.gz' SHA256SUMS && sha256sum -c SHA256SUMS) \
    || fail "原更新包校验失败"
  tar --no-same-owner -C "$ui" -xzf "$reuse/frontend/app.tar.gz"
else
  [[ -f $repo/frontend/node_modules/next/dist/bin/next ]] || fail "缺少 Linux 前端依赖"
  node=$(command -v node) || fail "请先启用本机 Node 环境"
  "$node" -e 'if(process.platform!=="linux"||process.arch!=="x64") process.exit(1)' || fail "需要 Linux x64 Node"

  echo "== 复制前端源码和 Linux 依赖到隔离目录"
  (
    cd "$repo/frontend"
    # Copy the pnpm symlink tree inside the project so standalone tracing is self-contained.
    tar --mode='u+rwX,go+rX,go-w' --exclude='.env*' --exclude='*.env' --exclude='.npmrc' --exclude='*.pem' \
      --exclude='*.key' --exclude='*.pfx' --exclude='*.p12' --exclude='.cache' \
      -cf - app components lib public node_modules next.config.ts package.json \
        pnpm-lock.yaml postcss.config.mjs tsconfig.json .eslintrc.json vitest.setup.ts
  ) | tar -C "$source_ui" -xf -

  echo "== 全新构建同源 Next.js 站点"
  (
    cd "$source_ui"
    env -i PATH="$(dirname "$node"):/usr/local/bin:/usr/bin:/bin" HOME="$work/home" \
      NEXT_PUBLIC_API_BASE_URL='' NEXT_TELEMETRY_DISABLED=1 NEXT_IGNORE_INCORRECT_LOCKFILE=1 \
      COREPACK_ENABLE_NETWORK=0 npm_config_offline=true CI=1 \
      "$node" node_modules/next/dist/bin/next build
  )
  # The workstation's native sharp libraries use glibc. Dockerfile.frontend-offline
  # takes only the matching musl binaries from the installed Alpine frontend image.
  tar -C "$source_ui/.next/standalone" \
    --exclude='@img+sharp-linux-x64@*' --exclude='@img+sharp-libvips-linux-x64@*' \
    --exclude='sharp-linux-x64' --exclude='sharp-libvips-linux-x64' \
    -cf - . | tar -C "$ui" -xf -
  cp -a "$source_ui/.next/static" "$ui/.next/"
  cp -a "$source_ui/public" "$ui/"
fi
[[ -s $ui/server.js && -s $ui/.next/BUILD_ID && -d $ui/.next/static/chunks ]] || fail "standalone 不完整"
if grep -rFq 'http://localhost:8080' "$ui/.next/static/chunks"; then
  fail "客户端产物含本地开发地址"
fi
if [[ -n $(find "$ui" \( -iname '.env*' -o -iname '*.env' -o -iname '*.pem' -o -iname '*.key' \
  -o -iname '*.pfx' -o -iname '*.p12' -o -name '.npmrc' -o -name id_rsa -o -name id_ed25519 -o -name '*.node' -o -name '*.so' -o -name '*.so.*' \) -print -quit) ]]; then
  fail "前端产物含环境文件、密钥文件或不兼容的原生模块"
fi
if grep -rEq -- '-----BEGIN ([A-Z]+ )*PRIVATE KEY-----' "$ui"; then fail "前端产物含私钥材料"; fi
while IFS= read -r -d '' link; do
  [[ $(readlink "$link") != /* && $(realpath -e "$link") == "$ui/"* ]] || fail "前端存在失效或外部符号链接"
done < <(find "$ui" -type l -print0)
tar -C "$ui" --owner=0 --group=0 --mode='u+rwX,go+rX,go-w' -czf "$stage/frontend/app.tar.gz" .

echo "== 组装应用更新包"
for name in backend frontend; do
  sed 's/\r$//' "$here/Dockerfile.$name-offline" > "$stage/$name/Dockerfile"
done
sed 's/\r$//' "$here/build-app-images.sh" > "$stage/build-images.sh"
sed 's/\r$//' "$here/APP-OFFLINE.md" > "$stage/README.md"
printf '%s\n' "$tag" > "$stage/TAG"
(cd "$stage" && sha256sum TAG README.md build-images.sh {backend,frontend}/{Dockerfile,app.tar.gz} > SHA256SUMS)
mkdir -p "$(dirname "$out")"
mkdir "$out" || fail "拒绝覆盖已有输出"
cp -a "$stage/." "$out/"
(cd "$out" && sha256sum -c SHA256SUMS)
echo "== 应用更新包 $tag 已生成于 $out"
