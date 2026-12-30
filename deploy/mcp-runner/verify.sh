#!/usr/bin/env bash
# One isolated, offline check. Uses only files shipped in this directory.
set -euo pipefail
export PATH=/usr/local/bin:/usr/bin:/bin
cd "$(dirname "$0")"
if [[ $# -gt 3 || ( $# -gt 0 && $1 != --agent ) ]]; then
  echo "usage: bash verify.sh [--agent [pgvector-image [minio-image]]]" >&2; exit 2
fi
sha256sum -c --quiet SHA256SUMS
test "$(uname -sm)" = "Linux x86_64" || { echo "Need Linux x86_64" >&2; exit 1; }
docker_local() { docker --host=unix:///var/run/docker.sock "$@"; }
docker_local info >/dev/null
umask 077
tmp=$(mktemp -d /tmp/hub-mcp-check-XXXXXXXX)
img="capability-hub-mcp-check:$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')"
pid=
imported=
pg=
s3=
cleanup() {
  if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" || true; fi
  if [[ -n $pg ]]; then docker_local container rm -fv "$pg" >/dev/null; fi
  if [[ -n $s3 ]]; then docker_local container rm -fv "$s3" >/dev/null; fi
  if [[ -n $imported ]] && ! docker_local image rm "$img" >/dev/null; then
    echo "Check incomplete. Inspect image $img and directory $tmp" >&2
    return 1
  fi
  if compgen -G "$tmp/data/hub-mcp-*" >/dev/null; then
    echo "Inspect incomplete installations in $tmp" >&2
    return 1
  fi
  rm -rf -- "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
install -m 755 mcp-runner "$tmp/mcp-runner"
export MCP_RUNNER_LISTEN="unix://$tmp/runner.sock" MCP_RUNNER_ROOT="$tmp/data" MCP_IMAGE_BINARY="$img"
unset MCP_RUNNER_SOCKET_GID MCP_IMAGE_PYTHON MCP_IMAGE_NODE
MCP_RUNNER_TOKEN=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
export MCP_RUNNER_TOKEN
docker_local image import base.tar "$img" >/dev/null
imported=1
"$tmp/mcp-runner" serve &
pid=$!
for i in {1..100}; do
  kill -0 "$pid"
  [[ ! -S $tmp/runner.sock ]] || break
  sleep 0.1
done
"$tmp/mcp-runner" verify
if [[ ${1:-} == --agent ]]; then
  pg_image=${2:-capability-hub-postgres:20261101-pg17}
  docker_local image inspect "$pg_image" >/dev/null
  install -m 755 agent-check "$tmp/agent-check"
  cp examples/warehouse-{stdio,streamable-http}.zip "$tmp/"
  POSTGRES_PASSWORD=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
  export POSTGRES_PASSWORD
  pg=$(docker_local run --pull=never -d -e POSTGRES_PASSWORD -e POSTGRES_USER=postgres \
    -p 127.0.0.1::5432 "$pg_image")
  pgport=$(docker_local port "$pg" 5432/tcp)
  [[ $pgport =~ ^127\.0\.0\.1:[0-9]+$ ]]
  for i in {1..90}; do
    if docker_local exec "$pg" pg_isready -h 127.0.0.1 -U postgres -q; then break; fi
    sleep 1
  done
  docker_local exec "$pg" pg_isready -h 127.0.0.1 -U postgres -q
  s3port=
  MINIO_ROOT_PASSWORD=
  if [[ -n ${3:-} ]]; then
    docker_local image inspect "$3" >/dev/null
    MINIO_ROOT_PASSWORD=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
    export MINIO_ROOT_PASSWORD
    s3=$(docker_local run --pull=never -d -p 127.0.0.1::9000 -e MINIO_ROOT_USER=mcpfixture \
      -e MINIO_ROOT_PASSWORD --tmpfs /data:rw,size=128m,mode=1777 --entrypoint minio "$3" server /data)
    s3port=$(docker_local port "$s3" 9000/tcp)
    [[ $s3port =~ ^127\.0\.0\.1:[0-9]+$ ]]
    sleep 1
    [[ $(docker_local inspect -f '{{.State.Running}}' "$s3") == true ]] || { echo "MinIO exited" >&2; exit 1; }
  fi
  # Never forward server credentials, S3 settings, proxies, or the site's DB URL.
  (
    while read -r var; do export -n "$var" 2>/dev/null || true; done < <(compgen -e)
    export PATH=/usr/bin:/bin HOME="$tmp" GIN_MODE=release KNOWLEDGE_TEST_DISPOSABLE=1
    export KNOWLEDGE_TEST_DATABASE_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:${pgport##*:}/postgres?sslmode=disable"
    export MCP_TEST_DIR="$tmp" MCP_TEST_TOKEN="$MCP_RUNNER_TOKEN" MCP_TEST_MINIO_PORT="${s3port##*:}"
    export MCP_TEST_MINIO_PASSWORD="$MINIO_ROOT_PASSWORD"
    exec "$tmp/agent-check" -test.timeout=5m -test.v -test.run '^TestMCPHostedDocker$'
  ) >"$tmp/result" 2>&1 || {
    grep -Eo -- '--- FAIL: [^ ]+|mcp_runtime_integration_test.go:[0-9]+:|node failed: .+' "$tmp/result" >&2 || true
    exit 1
  }
  grep -q -- '--- PASS: TestMCPHostedDocker/stdio ' "$tmp/result"
  grep -q -- '--- PASS: TestMCPHostedDocker/streamable-http ' "$tmp/result"
  echo "PASS market upload + approval → River → real Docker → grants → Agent (fixture model) → stop / restart / revoke"
fi
