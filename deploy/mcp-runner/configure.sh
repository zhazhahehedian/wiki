#!/usr/bin/env bash
# One-time preparation only, never change an existing deployment.
set -euo pipefail
export PATH=/usr/local/bin:/usr/bin:/bin
cd "$(dirname "$0")"
sha256sum -c --quiet SHA256SUMS
test "$(uname -sm)" = "Linux x86_64"
base=/opt/hub-mcp
gid=$(id -g hub-mcp)
test "$gid" -gt 0
test "$(id -gn hub-mcp)" = hub-mcp
test "$(id -u)" = 0
if [[ -e $base || -L $base ]]; then echo "$base already exists, aborting" >&2; exit 1; fi
docker_local() { docker --host=unix:///var/run/docker.sock "$@"; }
docker_local info >/dev/null
umask 077
token=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
test "${#token}" = 64
suffix=$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')
image=$(docker_local image import base.tar "capability-hub-mcp-base:$suffix")
[[ "$image" =~ ^sha256:[0-9a-f]{64}$ ]]
mkdir -m 755 "$base"
install -o root -g root -m 755 mcp-runner "$base/mcp-runner"
install -d -o hub-mcp -g hub-mcp -m 700 "$base/data"
install -d -o hub-mcp -g hub-mcp -m 750 "$base/socket"
printf '%s\n' "MCP_RUNNER_ROOT=$base/data" "MCP_RUNNER_SOCKET_GID=$gid" \
  "MCP_RUNNER_LISTEN=unix://$base/socket/node.sock" "MCP_RUNNER_TOKEN=$token" \
  "MCP_IMAGE_BINARY=$image" > "$base/node.env"
printf '%s\n' 'MCP_RUNNER_URL=unix:///run/hub-mcp/node.sock' "MCP_RUNNER_TOKEN=$token" > "$base/backend.env"
sed "s/__SOCKET_GID__/$gid/g" compose.runner.yaml > "$base/compose.runner.yaml"
install -m 644 hub-mcp.service "$base/"
echo "Prepared $base, no services started."
