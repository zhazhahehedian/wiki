// Package mcpdocker runs approved MCP packages on a dedicated Linux runner.
// Only Docker starts packaged programs. The web service needs no Docker socket.
package mcpdocker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

var (
	ErrInvalid     = errors.New("invalid MCP runner configuration or request")
	ErrBundle      = errors.New("invalid MCP package or checksum")
	ErrConflict    = errors.New("MCP instance ownership or specification mismatch")
	ErrNotFound    = errors.New("MCP instance is not deployed")
	ErrStopped     = errors.New("MCP instance is stopped")
	ErrUnavailable = errors.New("MCP runner storage or Docker unavailable")
	ErrProbe       = errors.New("MCP probe failed or exceeded limits")
)

type Config struct {
	Root, ProbePath, BinaryImage, PythonImage, NodeImage string
}

type Spec struct {
	ID, SHA256, Transport, Runtime, Entrypoint string
}

type Engine struct {
	cfg     Config
	run     func(context.Context, []byte, ...string) ([]byte, error)
	locks   sync.Map // active instance ID -> completion channel
	install chan struct{}
}

var (
	instanceID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	digest     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	imageRef   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,511}$`)
)

func New(cfg Config) (*Engine, error) {
	for _, p := range []string{cfg.Root, cfg.ProbePath} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" || strings.ContainsAny(p, ",\"\x00\r\n") {
			return nil, ErrInvalid
		}
	}
	if rel, ok := strings.CutPrefix(cfg.ProbePath, filepath.Join(cfg.Root, "hub-mcp-")); ok {
		if id, _, _ := strings.Cut(rel, "/"); validID(id) {
			return nil, ErrInvalid
		}
	}
	if cfg.BinaryImage == "" && cfg.PythonImage == "" && cfg.NodeImage == "" {
		return nil, ErrInvalid
	}
	for _, ref := range []string{cfg.BinaryImage, cfg.PythonImage, cfg.NodeImage} {
		if ref != "" && !imageRef.MatchString(ref) {
			return nil, ErrInvalid
		}
	}
	probe, err := os.Lstat(cfg.ProbePath)
	if err != nil || !probe.Mode().IsRegular() || probe.Mode()&0022 != 0 || probe.Mode()&0005 != 0005 {
		return nil, ErrInvalid
	}
	if err = os.MkdirAll(cfg.Root, 0700); err != nil {
		return nil, ErrUnavailable
	}
	dir, err := os.Lstat(cfg.Root)
	if err != nil || !dir.IsDir() || dir.Mode()&0022 != 0 {
		return nil, ErrInvalid
	}
	for _, p := range []string{cfg.Root, cfg.ProbePath} {
		if real, err := filepath.EvalSymlinks(p); err != nil || real != p {
			return nil, ErrInvalid
		}
	}
	e := &Engine{cfg: cfg, install: make(chan struct{}, 2)}
	e.run = e.docker
	return e, nil
}

func (e *Engine) image(runtime string) string {
	switch runtime {
	case "binary":
		return e.cfg.BinaryImage
	case "python":
		return e.cfg.PythonImage
	case "node":
		return e.cfg.NodeImage
	}
	return ""
}

func validID(id string) bool {
	return instanceID.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}

func (s Spec) valid() bool {
	return validID(s.ID) && digest.MatchString(s.SHA256) && mcpnode.ValidEntry(s.Runtime, s.Entrypoint) &&
		(s.Transport == "stdio" || s.Transport == "streamable-http")
}

func (e *Engine) lock(ctx context.Context, id string) (func(), error) {
	if !validID(id) {
		return nil, ErrInvalid
	}
	// Never block a stop behind a large download for an unrelated ID.
	done := make(chan struct{})
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		active, busy := e.locks.LoadOrStore(id, done)
		if !busy {
			return func() {
				e.locks.Delete(id)
				close(done)
			}, nil
		}
		select {
		case <-active.(chan struct{}):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// The marker and token live outside the mounted app. An interrupted create
// can be retried without adopting a pre-existing container of the same name.
type installation struct {
	Spec  Spec
	Token string
}

func (e *Engine) directory(id string) string {
	return filepath.Join(e.cfg.Root, "hub-mcp-"+id)
}

func (e *Engine) load(id string) (installation, error) {
	var m installation
	dir := e.directory(id)
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, ErrUnavailable
	}
	if !info.IsDir() || info.Mode()&0077 != 0 {
		return m, ErrConflict
	}
	path := filepath.Join(dir, "instance.json")
	if info, err = os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return m, ErrConflict
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &m) != nil || !m.Spec.valid() || m.Spec.ID != id || len(m.Token) < 26 {
		return installation{}, ErrConflict
	}
	if info, err = os.Lstat(filepath.Join(dir, "app")); err != nil || !info.IsDir() {
		return installation{}, ErrConflict
	}
	return m, nil
}

// Deploy installs the immutable package and creates a stopped container.
// A retry always verifies the incoming bytes, even for an existing instance.
func (e *Engine) Deploy(ctx context.Context, spec Spec, bundle io.Reader) error {
	if !spec.valid() || bundle == nil || e.image(spec.Runtime) == "" {
		return ErrInvalid
	}
	unlock, err := e.lock(ctx, spec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	select {
	case e.install <- struct{}{}:
		defer func() { <-e.install }()
	case <-ctx.Done():
		return ctx.Err()
	}
	m, err := e.load(spec.ID)
	if err != nil && err != ErrNotFound {
		return err
	}
	fresh := err == ErrNotFound
	if fresh {
		m = installation{Spec: spec, Token: rand.Text()}
	} else if m.Spec != spec {
		return ErrConflict
	}
	if err = e.installBundle(ctx, m, bundle, fresh); err != nil {
		return err
	}
	_, err = e.lookup(ctx, m)
	if err == ErrNotFound {
		return e.create(ctx, m)
	}
	return err
}

type container struct {
	id      string
	running bool
}

// Check the full spec before starting or executing anything. Use immutable
// Docker IDs for operations after lookup, including across a name reuse.
func (e *Engine) checked(ctx context.Context, spec Spec) (container, error) {
	if !spec.valid() || e.image(spec.Runtime) == "" {
		return container{}, ErrInvalid
	}
	m, err := e.load(spec.ID)
	if err != nil {
		return container{}, err
	}
	if m.Spec != spec {
		return container{}, ErrConflict
	}
	return e.lookup(ctx, m)
}

func (e *Engine) Start(ctx context.Context, spec Spec) error {
	unlock, err := e.lock(ctx, spec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := e.checked(ctx, spec)
	if err != nil || c.running {
		return err
	}
	_, err = e.run(ctx, nil, "container", "start", c.id)
	return err
}

func (e *Engine) Running(ctx context.Context, id string) (bool, error) {
	unlock, err := e.lock(ctx, id)
	if err != nil {
		return false, err
	}
	defer unlock()
	m, err := e.load(id)
	if err == ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	c, err := e.lookup(ctx, m)
	if err == ErrNotFound {
		return false, nil
	}
	return c.running, err
}

func (e *Engine) Stop(ctx context.Context, id string) error {
	return e.shutdown(ctx, id, false)
}

func (e *Engine) Remove(ctx context.Context, id string) error {
	return e.shutdown(ctx, id, true)
}

func (e *Engine) shutdown(ctx context.Context, id string, remove bool) error {
	unlock, err := e.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := e.load(id)
	if err == ErrNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	c, err := e.lookup(ctx, m)
	if err != nil && err != ErrNotFound {
		return err
	}
	if !remove {
		if c.running {
			_, err = e.run(ctx, nil, "container", "stop", "--time=5", c.id)
			return err
		}
		return nil
	}
	if err == nil {
		if _, err = e.run(ctx, nil, "container", "rm", "--force", c.id); err != nil {
			return err
		}
	}
	if os.RemoveAll(e.directory(id)) != nil {
		return ErrUnavailable
	}
	return nil
}

func (e *Engine) Probe(ctx context.Context, spec Spec, input []byte) ([]byte, error) {
	if len(input) > 20<<10 || !json.Valid(input) {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	unlock, err := e.lock(ctx, spec.ID)
	if err != nil {
		return nil, err
	}
	c, err := e.checked(ctx, spec)
	unlock() // allow stop/revoke while a potentially slow probe is in flight
	if err != nil {
		return nil, err
	}
	if !c.running {
		return nil, ErrStopped
	}
	out, err := e.run(ctx, input, "exec", "-i", c.id, "/hub-probe", "probe", spec.Transport, spec.Runtime, spec.Entrypoint)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(out) > mcpnode.MaxReply || !json.Valid(out) {
		return nil, ErrProbe
	}
	return out, nil
}
