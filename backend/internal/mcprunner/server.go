// Package mcprunner is used only by the isolated runner command. The public
// application never receives a Docker socket, even for single-host installs.
package mcprunner

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/mcpdocker"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

type Engine interface {
	Fence(context.Context, string, int64, string) error
	Deploy(context.Context, mcpdocker.Spec, io.Reader) error
	Start(context.Context, mcpdocker.Spec) error
	Stop(context.Context, string) error
	Remove(context.Context, string) error
	Running(context.Context, string) (bool, error)
	Probe(context.Context, mcpdocker.Spec, []byte) ([]byte, error)
}
type gate struct {
	active chan struct{}
	refs   int
}
type server struct {
	engine                   Engine
	token                    string
	mu                       sync.Mutex
	locks                    map[string]*gate
	calls, changes, shutdown chan struct{}
}

func NewHandler(engine Engine, token string) http.Handler {
	return &server{
		engine: engine, token: token, locks: make(map[string]*gate),
		calls: make(chan struct{}, 12), changes: make(chan struct{}, 2), shutdown: make(chan struct{}, 2),
	}
}

// At most one active and one queued read per instance, so a hot instance
// cannot occupy every slot. Waiting controls always retain their own capacity.
func (s *server) lock(ctx context.Context, id string, read bool) func() {
	s.mu.Lock()
	g := s.locks[id]
	if g == nil {
		g = &gate{active: make(chan struct{}, 1)}
		s.locks[id] = g
	}
	if read && g.refs >= 2 {
		s.mu.Unlock()
		return nil
	}
	g.refs++
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		g.refs--
		if g.refs == 0 {
			delete(s.locks, id)
		}
		s.mu.Unlock()
	}
	select {
	case g.active <- struct{}{}:
		return func() { <-g.active; release() }
	case <-ctx.Done():
		release()
		return nil
	}
}
func write(w http.ResponseWriter, code string, out mcpnode.Result) {
	w.Header().Set("Content-Type", "application/json")
	if code != "" {
		out = mcpnode.Result{Code: code}
		w.WriteHeader(409)
	}
	_ = json.NewEncoder(w).Encode(out)
}
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if len(s.token) < 32 || r.Method != "POST" || len(r.Header.Values("Authorization")) != 1 ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1 {
		w.WriteHeader(403)
		return
	}
	var spec mcpnode.Spec
	raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Mcp-Spec"))
	if err != nil || len(raw) > 2048 || json.Unmarshal(raw, &spec) != nil || !spec.Valid() {
		w.WriteHeader(400)
		return
	}
	action, ok := strings.CutPrefix(r.URL.Path, "/v1/")
	if !ok {
		w.WriteHeader(404)
		return
	}
	var slots chan struct{}
	timeout := 220 * time.Second
	switch action {
	case "call", "status":
		slots, timeout = s.calls, 10*time.Second
	case "deploy", "start", "restart":
		slots = s.changes
	case "stop", "remove":
		slots = s.shutdown
	default:
		w.WriteHeader(404)
		return
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		w.WriteHeader(429)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	// Drain the bounded request before waiting so HTTP/1 can detect a
	// disconnected caller while its request is queued behind another probe.
	var data []byte
	if action == "call" {
		data, err = io.ReadAll(io.LimitReader(r.Body, (20<<10)+1))
		if err != nil || len(data) > 20<<10 {
			w.WriteHeader(400)
			return
		}
	}
	unlock := s.lock(ctx, spec.ID, slots == s.calls)
	if unlock == nil {
		w.WriteHeader(429)
		return
	}
	defer unlock()
	if ctx.Err() != nil {
		w.WriteHeader(408)
		return
	}
	d := mcpdocker.Spec{ID: spec.ID, SHA256: spec.SHA256, Entrypoint: spec.Entrypoint, Transport: spec.Transport, Runtime: spec.Runtime}
	var out mcpnode.Result
	if err = s.engine.Fence(ctx, spec.ID, spec.Revision, action); err != nil {
		writeFailure(w, err)
		return
	}
	switch action {
	case "status":
		out.Running, err = s.engine.Running(ctx, d.ID)
	case "call":
		var in mcpnode.Input
		if json.Unmarshal(data, &in) != nil || in.Name == "" || len(in.Name) > 128 || len(in.Arguments) == 0 || in.Arguments[0] != '{' {
			w.WriteHeader(400)
			return
		}
		// A caller cannot smuggle executable flags, container options or extra
		// protocol fields through the probe request.
		data, _ = json.Marshal(in)
		out, err = s.probe(ctx, d, data)
		if err == nil && strings.TrimSpace(out.Text) == "" {
			err = mcpdocker.ErrProbe
		}
	case "remove", "stop", "deploy", "start", "restart":
		switch action {
		case "remove":
			err = s.engine.Remove(ctx, d.ID)
		case "stop":
			err = s.engine.Stop(ctx, d.ID)
		default:
			if action == "deploy" {
				// Re-deploy is permitted only from failed/absent. Remove the failed
				// instance even when a different entry point was selected this time.
				if err = s.engine.Remove(ctx, d.ID); err == nil {
					err = s.engine.Deploy(ctx, d, http.MaxBytesReader(w, r.Body, mcpnode.MaxBundle))
				}
			} else if action == "restart" {
				err = s.engine.Stop(ctx, d.ID)
			}
			if err == nil {
				err = s.engine.Start(ctx, d)
			}
			if err == nil {
				out, err = s.ready(ctx, d)
			}
			if err != nil {
				clean, stop := context.WithTimeout(context.Background(), 12*time.Second)
				_ = s.engine.Stop(clean, d.ID)
				stop()
			}
		}
	}
	if err != nil {
		writeFailure(w, err)
		return
	}
	write(w, "", out)
}

func writeFailure(w http.ResponseWriter, err error) {
	code := "engine"
	switch {
	case errors.Is(err, mcpdocker.ErrStale):
		code = "stale"
	case errors.Is(err, mcpdocker.ErrBundle):
		code = "bundle"
	case errors.Is(err, mcpdocker.ErrInvalid):
		code = "invalid"
	case errors.Is(err, mcpdocker.ErrProbe):
		code = "probe"
	case errors.Is(err, mcpdocker.ErrStopped), errors.Is(err, mcpdocker.ErrNotFound):
		code = "stopped"
	case errors.Is(err, mcpdocker.ErrConflict):
		code = "conflict"
	}
	write(w, code, mcpnode.Result{})
}
func (s *server) probe(ctx context.Context, d mcpdocker.Spec, data []byte) (mcpnode.Result, error) {
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := s.engine.Probe(call, d, data)
	var out mcpnode.Result
	if err != nil {
		return out, err
	}
	if len(raw) > mcpnode.MaxReply || json.Unmarshal(bytes.TrimSpace(raw), &out) != nil || len(out.Tools) > 100 || out.Code != "" {
		return mcpnode.Result{}, mcpdocker.ErrProbe
	}
	return out, nil
}
func (s *server) ready(ctx context.Context, d mcpdocker.Spec) (mcpnode.Result, error) {
	limit, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		out, err := s.probe(limit, d, []byte("{}"))
		if err == nil && len(out.Tools) > 0 {
			out.Running = true
			return out, nil
		}
		if d.Transport == "stdio" {
			return mcpnode.Result{}, mcpdocker.ErrProbe
		}
		select {
		case <-limit.Done():
			return mcpnode.Result{}, mcpdocker.ErrProbe
		case <-time.After(600 * time.Millisecond):
		}
	}
}
