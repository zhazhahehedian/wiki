//go:build !linux

package mcpprobe

import "os/exec"

// Only Linux containers are deployment targets.
func isolateProcess(cmd *exec.Cmd) func() {
	return func() { _ = cmd.Process.Kill() }
}
