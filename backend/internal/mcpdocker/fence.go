package mcpdocker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

var ErrStale = errors.New("stale MCP runtime command")

type watermark struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
}

func management(action string) bool {
	switch action {
	case "deploy", "start", "restart", "stop", "remove":
		return true
	}
	return false
}

// Fence is called under the runner's per-instance lock before dispatch.
// Keep the high-water mark outside the installation so even a remove for
// an as-yet absent instance fences delayed deploys across runner restarts.
func (e *Engine) Fence(ctx context.Context, id string, revision int64, action string) error {
	if revision <= 0 || (!management(action) && action != "call" && action != "status") {
		return ErrInvalid
	}
	unlock, err := e.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(e.cfg.Root, ".revision-"+id)
	var last watermark
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() > 128 || info.Mode()&0077 != 0 {
			return ErrConflict
		}
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, &last) != nil || last.Revision <= 0 || !management(last.Action) {
			return ErrConflict
		}
	} else if !os.IsNotExist(err) {
		return ErrUnavailable
	}
	if revision < last.Revision {
		return ErrStale
	}
	if !management(action) {
		if action == "call" && (last.Action == "stop" || last.Action == "remove") {
			return ErrStale
		}
		return nil
	}
	if revision == last.Revision {
		if action == last.Action {
			return nil // retry after a lost response or unfinished operation
		}
		// The backend can stop a just-started service at the same revision
		// when its tool discovery fails validation. Never reverse that stop.
		if action != "stop" || last.Action == "remove" {
			return ErrStale
		}
	}
	raw, _ := json.Marshal(watermark{revision, action})
	f, err := os.CreateTemp(e.cfg.Root, ".pending-revision-")
	if err != nil {
		return ErrUnavailable
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Rename(f.Name(), path) != nil {
		return ErrUnavailable
	}
	dir, err := os.Open(e.cfg.Root)
	if err != nil {
		return ErrUnavailable
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return ErrUnavailable
	}
	return nil
}
