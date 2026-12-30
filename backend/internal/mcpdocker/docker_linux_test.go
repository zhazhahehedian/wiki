package mcpdocker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A local test double for the CLI boundary only. No daemon or uploaded
// executable is involved. PATH contains only the test directory.
func TestDockerCLIEnvironmentAndLimits(t *testing.T) {
	e := testEngine(t)
	bin := t.TempDir()
	const stub = `#!/bin/sh
test "$1" = "--config" && test "$2" = "$HOME" && test -d "$2" || exit 2
test "$3" = "--host=unix:///var/run/docker.sock" || exit 3
test -z "$DOCKER_HOST$DOCKER_CONFIG$MCP_TOKEN$HTTP_PROXY" || exit 4
case "$4" in
  consume) read -r line; printf '%s' "$line" ;;
  fail) echo sensitive >&2; echo sensitive; exit 7 ;;
  overflow) /bin/dd if=/dev/zero bs=1048576 count=2 2>/dev/null ;;
  *) exit 8 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, name := range []string{"MCP_TOKEN", "DOCKER_HOST", "DOCKER_CONFIG", "HTTP_PROXY"} {
		t.Setenv(name, "fixture")
	}
	if data, err := e.docker(t.Context(), []byte("stdin\n"), "consume"); err != nil || string(data) != "stdin" {
		t.Fatal("unsafe environment or incorrect input", err)
	}
	for _, op := range []string{"fail", "overflow"} {
		if data, err := e.docker(t.Context(), nil, op); err != ErrUnavailable || data != nil {
			t.Fatal("leaked Docker output", op, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.docker(ctx, nil, "consume"); err != context.Canceled {
		t.Fatal("cancellation", err)
	}
	if files, err := os.ReadDir(e.cfg.Root); err != nil || len(files) != 0 {
		t.Fatal("left CLI configuration files", err)
	}
}
