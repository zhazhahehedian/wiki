#!/usr/bin/env bash
# Build on Linux/WSL with pre-populated Go module cache. No Docker is needed.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:?pass an output directory}
mkdir -p "$out"
out=$(cd "$out" && pwd)
name=mcp-runner-linux-amd64
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
dst="$tmp/$name"
mkdir -p "$dst"/{licenses,examples} "$tmp/base/app"
cd "$here/../../backend"
export GOPROXY=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 GOTOOLCHAIN=local GOWORK=off
go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o "$dst/mcp-runner" ./cmd/mcp-runner
go test -c -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o "$dst/agent-check" ./internal/http
for protocol in stdio streamable-http; do
  go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w -X main.transport=$protocol" \
    -o "$tmp/$protocol" ./internal/mcpprobe/testdata/warehouse
done
cp third_party/mcp/LICENSE.* "$dst/licenses/"
cp "$(go env GOROOT)/LICENSE" "$dst/licenses/LICENSE.go"
cp "$(go env GOMODCACHE)/github.com/google/uuid@v1.6.0/LICENSE" "$dst/licenses/LICENSE.uuid"
cp "$dst/licenses/LICENSE.go" "$tmp/base/LICENSE"
tar --numeric-owner --owner=0 --group=0 -C "$tmp/base" -cf "$dst/base.tar" .
cp "$here"/{README.md,verify.sh,configure.sh,hub-mcp.service,compose.runner.yaml} "$dst/"
cp "$here/examples/tools.json" "$dst/examples/"
chmod 755 "$dst"/{mcp-runner,verify.sh,configure.sh}
python3 - "$tmp" "$dst/examples" "$here/examples" <<'PY'
from pathlib import Path
from sys import argv
from zipfile import ZipFile, ZIP_DEFLATED
tmp, out, src = map(Path,argv[1:])
for kind, entry, source in [
    ('stdio','server',tmp/'stdio'),
    ('streamable-http','server',tmp/'streamable-http'),
    ('python','server.py',src/'python/server.py'),
    ('node','server.cjs',src/'node/server.cjs'),
]:
    with ZipFile(out/('warehouse-'+kind+'.zip'),'w',ZIP_DEFLATED) as z:
        z.write(source,entry)
PY
(cd "$dst"; sha256sum mcp-runner agent-check *.sh *.service *.yaml base.tar examples/* licenses/* README.md > SHA256SUMS)
tar --numeric-owner --owner=0 --group=0 -C "$tmp" -czf "$out/$name.tar.gz" "$name"
(cd "$out"; sha256sum "$name.tar.gz" | tee "$name.tar.gz.sha256")
