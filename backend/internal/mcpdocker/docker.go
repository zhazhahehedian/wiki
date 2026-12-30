package mcpdocker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxIO      = 1 << 20
	idLabel    = "org.capability-hub.mcp.instance"
	ownerLabel = "org.capability-hub.mcp.installation"
)

func (m installation) owner() string {
	raw, _ := json.Marshal(m)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (e *Engine) lookup(ctx context.Context, m installation) (container, error) {
	name := "hub-mcp-" + m.Spec.ID
	// A successful, empty ls is distinct from an inaccessible daemon. Match
	// both the exact name and the installation-specific ownership label.
	format := `{{.ID}} {{.Names}} {{.State}} {{.Label "` + idLabel + `"}} {{.Label "` + ownerLabel + `"}}`
	raw, err := e.run(ctx, nil, "container", "ls", "--all", "--no-trunc",
		"--filter", "name=^/"+name+"$", "--format", format)
	if err != nil {
		return container{}, err
	}
	row := strings.TrimSpace(string(raw))
	if row == "" {
		// Renaming a container must not make it look safe to delete its
		// still-mounted app directory or create a second copy.
		byLabel, err := e.run(ctx, nil, "container", "ls", "--all", "--no-trunc",
			"--filter", "label="+idLabel+"="+m.Spec.ID, "--format", "{{.ID}}")
		if err != nil {
			return container{}, err
		}
		if len(bytes.TrimSpace(byLabel)) != 0 {
			return container{}, ErrConflict
		}
		return container{}, ErrNotFound
	}
	fields := strings.Split(row, " ")
	if len(fields) != 5 || !digest.MatchString(fields[0]) || fields[1] != name || fields[3] != m.Spec.ID || fields[4] != m.owner() {
		return container{}, ErrConflict
	}
	return container{id: fields[0], running: fields[2] == "running"}, nil
}

func (e *Engine) create(ctx context.Context, m installation) error {
	s := m.Spec
	// Pin the local image ID for this create and reject image-declared
	// anonymous volumes, which bypass a read-only root filesystem.
	raw, err := e.run(ctx, nil, "image", "inspect", "--format",
		"{{json .}}", e.image(s.Runtime))
	if err != nil {
		return err
	}
	// Some Docker versions omit Volumes entirely for a scratch image.
	var manifest struct {
		ID     string `json:"Id"`
		Config *struct{ Volumes map[string]json.RawMessage }
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Config == nil || len(manifest.Config.Volumes) > 0 {
		return ErrInvalid
	}
	image := manifest.ID
	if !strings.HasPrefix(image, "sha256:") || !digest.MatchString(strings.TrimPrefix(image, "sha256:")) {
		return ErrInvalid
	}
	args := []string{
		"container", "create", "--name", "hub-mcp-" + s.ID,
		"--label", idLabel + "=" + s.ID, "--label", ownerLabel + "=" + m.owner(),
		"--pull=never", "--restart=no", "--no-healthcheck", "--init",
		"--network=none", "--user=65532:65532", "--cap-drop=ALL",
		"--security-opt=no-new-privileges=true", "--read-only",
		"--cpus=1", "--memory=256m", "--memory-swap=256m", "--pids-limit=64",
		"--ulimit=nofile=512:512", "--ulimit=core=0:0", "--log-driver=none",
		"--shm-size=16m", "--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777",
		"--mount", "type=bind,src=" + filepath.Join(e.directory(s.ID), "app") + ",dst=/app,readonly",
		"--mount", "type=bind,src=" + e.cfg.ProbePath + ",dst=/hub-probe,readonly",
		"--workdir=/app", "--env=HOME=/tmp", "--entrypoint",
	}
	entry := "/app/" + s.Entrypoint
	if s.Transport == "stdio" {
		args = append(args, "/hub-probe", image, "idle")
	} else {
		switch s.Runtime {
		case "binary":
			args = append(args, entry, image)
		case "python":
			args = append(args, "python3", image, entry)
		case "node":
			args = append(args, "node", image, entry)
		}
	}
	_, err = e.run(ctx, nil, args...)
	return err
}

type cappedOutput struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	if len(p) > maxIO-w.buf.Len() {
		w.cancel()
		return 0, ErrProbe
	}
	return w.buf.Write(p)
}

func (e *Engine) docker(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	if input == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	// Docker can inject proxy credentials from the caller's ~/.docker.
	// Use an empty config and pin the local daemon even on a developer host.
	config, err := os.MkdirTemp(e.cfg.Root, ".docker-")
	if err != nil {
		return nil, ErrUnavailable
	}
	defer os.RemoveAll(config)
	args = append([]string{"--config", config, "--host=unix:///var/run/docker.sock"}, args...)
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, "docker", args...)
	cmd.Env = []string{"HOME=" + config, "PATH=/usr/local/bin:/usr/bin:/bin"}
	cmd.WaitDelay = 2 * time.Second
	out := &cappedOutput{cancel: cancel}
	cmd.Stdout = out
	// Discard stderr. It may contain bundle output, host paths or daemon
	// configuration, none of which belongs in a response or a log.
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnavailable
	}
	return out.buf.Bytes(), nil
}
