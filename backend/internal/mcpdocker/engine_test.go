package mcpdocker

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testID = "bb011b04-ef7e-4f65-8c7c-f6ab4d12ff32"

var (
	dockerID   = strings.Repeat("a", 64)
	localImage = "sha256:" + strings.Repeat("b", 64)
)

func testEngine(t *testing.T) *Engine {
	t.Helper()
	base := t.TempDir()
	cfg := Config{Root: filepath.Join(base, "work"), ProbePath: filepath.Join(base, "probe"),
		BinaryImage: "local/binary:v1", PythonImage: "local/python:v2", NodeImage: "local/node:v3"}
	if err := os.WriteFile(cfg.ProbePath, []byte("fixture"), 0755); err != nil || os.Chmod(cfg.ProbePath, 0755) != nil {
		t.Fatal("probe fixture unavailable")
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.run = func(context.Context, []byte, ...string) ([]byte, error) {
		t.Fatal("unexpected Docker invocation")
		return nil, ErrUnavailable
	}
	return e
}

type member struct {
	name string
	mode fs.FileMode
}

func fixture(t *testing.T, members ...member) ([]byte, Spec) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range members {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		h.SetMode(f.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if !f.mode.IsDir() && !strings.HasSuffix(f.name, "/") {
			if _, err = w.Write([]byte("inert package fixture")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), Spec{testID, hex.EncodeToString(h[:]), "stdio", "binary", "bin/server"}
}

func TestRejectUnsafeBundlesAndDeleteTargets(t *testing.T) {
	e := testEngine(t)
	entry := member{"bin/server", 0644}
	for _, invalid := range []member{
		{"../../escape", 0644}, {"/tmp/absolute", 0644}, {`C:\escape`, 0644}, {"bin/../escape", 0644},
		{"bin/socket", fs.ModeSocket}, {"link", fs.ModeSymlink}, {"link/", fs.ModeSymlink},
		{"bin/server", 0644}, {"BIN/SERVER", 0644}, {"BIN", 0644}, {"bin/server/child", 0644},
		{"X\x00Y", 0644}, {"bin//file", 0644}, {strings.Repeat("z", 241), 0644},
	} {
		data, s := fixture(t, entry, invalid)
		if err := e.Deploy(t.Context(), s, bytes.NewReader(data)); err != ErrBundle {
			t.Fatalf("unsafe member %q: %v", invalid.name, err)
		}
	}
	data, s := fixture(t, entry)
	if err := e.Deploy(t.Context(), s, strings.NewReader("different")); err != ErrBundle {
		t.Fatal("ignored checksum mismatch", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.Deploy(ctx, s, bytes.NewReader(data)); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	s.Entrypoint = "missing"
	if err := e.Deploy(t.Context(), s, bytes.NewReader(data)); err != ErrBundle {
		t.Fatal("accepted a missing entrypoint", err)
	}
	if names, err := os.ReadDir(e.cfg.Root); err != nil || len(names) != 0 {
		t.Fatal("failed deploy left data", err, names)
	}
	for _, id := range []string{"", "../escape", strings.ToUpper(testID), "--all"} {
		if e.Remove(t.Context(), id) != ErrInvalid {
			t.Fatal("accepted invalid target", id)
		}
	}
	if err := os.Symlink(filepath.Dir(e.cfg.ProbePath), e.directory(testID)); err != nil {
		t.Fatal(err)
	}
	if err := e.Remove(t.Context(), testID); err != ErrConflict {
		t.Fatal("accepted a linked instance directory", err)
	}
}

func TestRejectUnsafeOperatorSettings(t *testing.T) {
	e := testEngine(t)
	for _, change := range []func(*Config){
		func(c *Config) { c.Root = "." },
		func(c *Config) { c.Root += ",dst=/elsewhere" },
		func(c *Config) { c.BinaryImage = "--privileged" },
		func(c *Config) { c.PythonImage = "local/python --network host" },
		func(c *Config) { c.ProbePath = filepath.Join(e.directory(testID), "app", "probe") },
	} {
		cfg := e.cfg
		change(&cfg)
		if _, err := New(cfg); err != ErrInvalid {
			t.Fatal("unsafe runner setting", err)
		}
	}
	if err := os.Chmod(e.cfg.ProbePath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(e.cfg); err != ErrInvalid {
		t.Fatal("container UID cannot execute private probe")
	}
}

func TestContainerPolicyAndFixedEntrypoints(t *testing.T) {
	for _, tc := range []struct {
		transport, runtime, entry string
		want                      []string
	}{
		{"stdio", "python", "main.py", []string{"/hub-probe", localImage, "idle"}},
		{"streamable-http", "binary", "bin/server", []string{"/app/bin/server", localImage}},
		{"streamable-http", "python", "src/main.py", []string{"python3", localImage, "/app/src/main.py"}},
		{"streamable-http", "node", "index.mjs", []string{"node", localImage, "/app/index.mjs"}},
	} {
		t.Run(tc.transport+"-"+tc.runtime, func(t *testing.T) {
			e := testEngine(t)
			data, s := fixture(t, member{tc.entry, 0777}, member{"other", 0777})
			s.Runtime, s.Transport, s.Entrypoint = tc.runtime, tc.transport, tc.entry
			app := filepath.Join(e.directory(s.ID), "app")
			var created bool
			e.run = func(_ context.Context, input []byte, args ...string) ([]byte, error) {
				if input != nil {
					t.Fatal("unexpected input")
				}
				switch args[1] {
				case "ls":
					return nil, nil
				case "inspect":
					if args[0] != "image" || args[len(args)-1] != e.image(tc.runtime) {
						t.Fatal("wrong image")
					}
					return []byte(`{"Id":"` + localImage + `","Config":{}}`), nil
				case "create":
					created = true
					for _, arg := range []string{
						"--pull=never", "--init", "--network=none", "--user=65532:65532", "--cap-drop=ALL",
						"--security-opt=no-new-privileges=true", "--read-only", "--cpus=1", "--memory=256m",
						"--pids-limit=64", "--log-driver=none", "--no-healthcheck",
						"--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777",
						"type=bind,src=" + app + ",dst=/app,readonly",
						"type=bind,src=" + e.cfg.ProbePath + ",dst=/hub-probe,readonly",
						idLabel + "=" + s.ID,
					} {
						if !slices.Contains(args, arg) {
							t.Fatal("missing policy", arg)
						}
					}
					if !slices.Equal(args[slices.Index(args, "--entrypoint")+1:], tc.want) {
						t.Fatal("wrong entrypoint")
					}
					for _, arg := range args {
						if strings.Contains(arg, "docker.sock") || strings.HasPrefix(arg, "--privileged") || strings.HasPrefix(arg, "--publish") {
							t.Fatal("unexpected runtime privileges")
						}
					}
					return []byte(dockerID), nil
				}
				t.Fatal("unexpected Docker command")
				return nil, ErrUnavailable
			}
			if err := e.Deploy(t.Context(), s, bytes.NewReader(data)); err != nil || !created {
				t.Fatal("deploy", err)
			}
			want := fs.FileMode(0444)
			if tc.runtime == "binary" {
				want = 0555
			}
			for path, perm := range map[string]fs.FileMode{tc.entry: want, "other": 0444, ".": 0755} {
				if info, err := os.Stat(filepath.Join(app, path)); err != nil || info.Mode().Perm() != perm {
					t.Fatal("mount permissions", path, info, err)
				}
			}
		})
	}
}

func TestRetryLifecycleProbeAndOwnership(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	data, s := fixture(t, member{"bin/server", 0644})
	input := []byte(`{"name":"lookup","arguments":{}}`)
	owner, state := "", ""
	response := []byte(`{"text":"ok"}`)
	create, remove := 0, 0
	e.run = func(_ context.Context, in []byte, args ...string) ([]byte, error) {
		if args[0] == "exec" {
			if state != "running" || !bytes.Equal(in, input) || !slices.Equal(args, []string{"exec", "-i", dockerID, "/hub-probe", "probe", "stdio", "binary", "bin/server"}) {
				t.Fatal("invalid probe arguments")
			}
			return response, nil
		}
		switch args[1] {
		case "ls":
			if state == "" {
				return nil, nil
			}
			if state == "renamed" {
				if slices.Contains(args, "label="+idLabel+"="+s.ID) {
					return []byte(dockerID), nil
				}
				return nil, nil
			}
			return []byte(dockerID + " hub-mcp-" + s.ID + " " + state + " " + s.ID + " " + owner + "\n"), nil
		case "inspect":
			return []byte(`{"Id":"` + localImage + `","Config":{"Volumes":null}}`), nil
		case "create":
			create++
			for _, arg := range args {
				if v, ok := strings.CutPrefix(arg, ownerLabel+"="); ok {
					owner = v
				}
			}
			if create == 1 {
				return nil, ErrUnavailable
			}
			state = "created"
			return []byte(dockerID), nil
		}
		if args[len(args)-1] != dockerID || owner == "foreign" {
			t.Fatal("unowned or mutable operation target")
		}
		switch args[1] {
		case "start":
			state = "running"
		case "stop":
			state = "exited"
		case "rm":
			remove++
			state = ""
		default:
			t.Fatal("unexpected command")
		}
		return nil, nil
	}
	deploy := func() error { return e.Deploy(ctx, s, bytes.NewReader(data)) }
	if deploy() != ErrUnavailable || deploy() != nil || deploy() != nil || create != 2 {
		t.Fatal("failed deployment retry")
	}
	if e.Deploy(ctx, s, strings.NewReader("changed")) != ErrBundle {
		t.Fatal("retries skipped checksum")
	}
	if _, err := e.Probe(ctx, s, input); err != ErrStopped {
		t.Fatal("probe on stopped container", err)
	}
	if e.Start(ctx, s) != nil || e.Start(ctx, s) != nil {
		t.Fatal("start")
	}
	if running, err := e.Running(ctx, s.ID); !running || err != nil {
		t.Fatal("status", running, err)
	}
	if out, err := e.Probe(ctx, s, input); err != nil || !bytes.Equal(out, response) {
		t.Fatal("probe", err)
	}
	for _, invalid := range [][]byte{[]byte("private diagnostic"), bytes.Repeat([]byte(" "), maxIO+1)} {
		response = invalid
		if out, err := e.Probe(ctx, s, input); err != ErrProbe || len(out) != 0 {
			t.Fatal("unexpected probe response leaked")
		}
	}
	changed := s
	changed.Entrypoint = "new-entry"
	if e.Start(ctx, changed) != ErrConflict || e.Deploy(ctx, changed, bytes.NewReader(data)) != ErrConflict {
		t.Fatal("accepted different spec")
	}
	saved := owner
	owner = "foreign"
	if e.Stop(ctx, s.ID) != ErrConflict || e.Remove(ctx, s.ID) != ErrConflict {
		t.Fatal("foreign container accepted")
	}
	if _, err := e.Probe(ctx, s, input); err != ErrConflict {
		t.Fatal("foreign probe accepted")
	}
	owner = saved
	state = "renamed"
	if e.Remove(ctx, s.ID) != ErrConflict {
		t.Fatal("removed a directory still mounted in a renamed container")
	}
	state = "running"
	if e.Stop(ctx, s.ID) != nil || state != "exited" || e.Remove(ctx, s.ID) != nil || e.Remove(ctx, s.ID) != nil || remove != 1 {
		t.Fatal("stop/remove")
	}
	if _, err := os.Stat(e.directory(s.ID)); !os.IsNotExist(err) {
		t.Fatal("instance directory survived removal")
	}
}
