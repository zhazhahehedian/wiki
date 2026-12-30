package mcpdocker

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

// Keep the runner independent of the registry and enforce its package limits
// again at the extraction boundary.
const (
	maxPackage  = mcpnode.MaxBundle
	maxExpanded = 2 << 30
	maxEntries  = 20000
)

func validPath(name string) bool {
	if len(name) > 240 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:<>\"|?*") {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, p := range strings.Split(name, "/") {
		if p != strings.TrimSpace(p) || strings.HasSuffix(p, ".") {
			return false
		}
	}
	return true
}

type cancelReader struct {
	ctx    context.Context
	reader io.Reader
}

// zip.NewReader materializes the entire central directory before returning
// its file count. Bound that read separately from the much larger ZIP body.
type archiveReader struct {
	ctx          context.Context
	file         *os.File
	metadataLeft int
}

func (r *archiveReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.metadataLeft >= 0 {
		if len(p) > r.metadataLeft {
			return 0, ErrBundle
		}
		r.metadataLeft -= len(p)
	}
	return r.file.ReadAt(p, off)
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func (e *Engine) installBundle(ctx context.Context, m installation, bundle io.Reader, fresh bool) error {
	tmp, err := os.CreateTemp(e.cfg.Root, ".bundle-")
	if err != nil {
		return ErrUnavailable
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(cancelReader{ctx, bundle}, maxPackage+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return ErrUnavailable
	}
	if size > maxPackage || hex.EncodeToString(hash.Sum(nil)) != m.Spec.SHA256 {
		return ErrBundle
	}
	if !fresh {
		return nil
	}
	src := &archiveReader{ctx: ctx, file: tmp, metadataLeft: 16 << 20}
	z, err := zip.NewReader(src, size)
	src.metadataLeft = -1
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || len(z.File) == 0 || len(z.File) > maxEntries {
		return ErrBundle
	}
	stage, err := os.MkdirTemp(e.cfg.Root, ".install-")
	if err != nil {
		return ErrUnavailable
	}
	defer os.RemoveAll(stage)
	dir := filepath.Join(stage, "app")
	if os.Mkdir(dir, 0755) != nil {
		return ErrUnavailable
	}
	if err = unpack(ctx, dir, z, m.Spec); err != nil {
		return err
	}
	raw, _ := json.Marshal(m)
	if err = ctx.Err(); err != nil {
		return err
	}
	if os.WriteFile(filepath.Join(stage, "instance.json"), raw, 0600) != nil ||
		os.Rename(stage, e.directory(m.Spec.ID)) != nil {
		return ErrUnavailable
	}
	return nil
}

func unpack(ctx context.Context, dir string, z *zip.Reader, spec Spec) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrUnavailable
	}
	defer root.Close()
	seen := make(map[string]bool, len(z.File))
	dirs := make(map[string]string)
	var total uint64
	found := false
	for _, f := range z.File {
		if err = ctx.Err(); err != nil {
			return err
		}
		name := strings.TrimSuffix(f.Name, "/")
		key := strings.ToLower(name)
		mode := f.Mode()
		if _, duplicate := seen[key]; !validPath(name) || duplicate || f.Flags&1 != 0 || (f.Method != zip.Store && f.Method != zip.Deflate) ||
			(mode.Type() != fs.ModeDir && !mode.IsRegular()) || f.UncompressedSize64 > maxExpanded-total {
			return ErrBundle
		}
		// Implicit parents count too. A small ZIP containing thousands of
		// deep paths must not create millions of directories on the host.
		if prior := dirs[key]; prior != "" && (!mode.IsDir() || prior != name) {
			return ErrBundle
		}
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			parent := strings.ToLower(p)
			if dir, exists := seen[parent]; exists && !dir {
				return ErrBundle
			}
			if prior := dirs[parent]; prior != "" && prior != p {
				return ErrBundle
			}
			dirs[parent] = p
			if len(dirs) > maxEntries {
				return ErrBundle
			}
		}
		seen[key] = mode.IsDir()
		total += f.UncompressedSize64
		if mode.IsDir() {
			dirs[key] = name
			if len(dirs) > maxEntries || f.UncompressedSize64 != 0 || root.MkdirAll(name, 0755) != nil {
				return ErrBundle
			}
			continue
		}
		perm := fs.FileMode(0444)
		if name == spec.Entrypoint {
			if f.UncompressedSize64 == 0 {
				return ErrBundle
			}
			found = true
			if spec.Runtime == "binary" {
				perm = 0555
			}
		}
		if err = unpackFile(ctx, root, f, perm); err != nil {
			return err
		}
	}
	if !found {
		return ErrBundle
	}
	// A restrictive runner umask must not prevent the container's unrelated
	// non-root UID from traversing the read-only app mount.
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && d.IsDir() {
			err = root.Chmod(name, 0755)
		}
		return err
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return ErrUnavailable
	}
	return nil
}

func unpackFile(ctx context.Context, root *os.Root, f *zip.File, perm fs.FileMode) error {
	r, err := f.Open()
	if err != nil {
		return ErrBundle
	}
	defer r.Close()
	if root.MkdirAll(path.Dir(f.Name), 0755) != nil {
		return ErrBundle
	}
	file, err := root.OpenFile(f.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ErrBundle
	}
	n, err := io.Copy(file, io.LimitReader(cancelReader{ctx, r}, int64(f.UncompressedSize64)+1))
	chmodErr := file.Chmod(perm)
	closeErr := file.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || uint64(n) != f.UncompressedSize64 {
		return ErrBundle
	}
	if chmodErr != nil || closeErr != nil {
		return ErrUnavailable
	}
	return nil
}
