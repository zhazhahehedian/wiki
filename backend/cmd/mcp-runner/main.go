// mcp-runner is the only component with access to the host Docker engine.
// Its two in-container modes never load host configuration.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/mcpdocker"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpprobe"
	"github.com/zenith-wang/it-wiki/backend/internal/mcprunner"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "idle" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer stop()
		<-ctx.Done()
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "probe" {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		// A disconnected docker exec client need not terminate its process.
		time.AfterFunc(10*time.Second, func() { os.Exit(1) })
		if err := mcpprobe.Run(ctx, os.Args[2], os.Args[3], os.Args[4], os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	var run func() error
	if len(os.Args) == 2 && os.Args[1] == "serve" {
		run = serve
	} else if len(os.Args) == 2 && os.Args[1] == "verify" {
		run = verify
	} else {
		fmt.Fprintln(os.Stderr, "usage: mcp-runner serve | verify")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "MCP runner:", err)
		os.Exit(1)
	}
}

func localSocket(path string) (net.Listener, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("expected absolute socket path")
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode()&0022 != 0 {
		return nil, errors.New("use a dedicated socket directory without group or other writes")
	}
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		c, e := net.DialTimeout("unix", path, time.Second)
		if e == nil {
			c.Close()
			return nil, errors.New("socket already in use")
		}
		if errors.Is(e, syscall.ECONNREFUSED) {
			if e = os.Remove(path); e != nil {
				return nil, e
			}
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if val := os.Getenv("MCP_RUNNER_SOCKET_GID"); val != "" {
		gid, e := strconv.Atoi(val)
		if e != nil || gid <= 0 || os.Chown(path, -1, gid) != nil {
			l.Close()
			return nil, errors.New("cannot set socket group")
		}
	}
	if err = os.Chmod(path, 0660); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func serve() error {
	token := os.Getenv("MCP_RUNNER_TOKEN")
	if len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return errors.New("set a random MCP_RUNNER_TOKEN of at least 32 characters")
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	engine, err := mcpdocker.New(mcpdocker.Config{Root: os.Getenv("MCP_RUNNER_ROOT"), ProbePath: bin, BinaryImage: os.Getenv("MCP_IMAGE_BINARY"), PythonImage: os.Getenv("MCP_IMAGE_PYTHON"), NodeImage: os.Getenv("MCP_IMAGE_NODE")})
	if err != nil {
		return err
	}
	endpoint := os.Getenv("MCP_RUNNER_LISTEN")
	var listener net.Listener
	switch {
	case strings.HasPrefix(endpoint, "unix://"):
		listener, err = localSocket(strings.TrimPrefix(endpoint, "unix://"))
	case strings.HasPrefix(endpoint, "https://"):
		cert, e := tls.LoadX509KeyPair(os.Getenv("MCP_RUNNER_TLS_CERT"), os.Getenv("MCP_RUNNER_TLS_KEY"))
		if e != nil {
			return errors.New("cannot load runner TLS certificate and key")
		}
		listener, err = tls.Listen("tcp", strings.TrimPrefix(endpoint, "https://"), &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	default:
		return errors.New("MCP_RUNNER_LISTEN must be unix:///absolute/path or https://host:port")
	}
	if err != nil {
		return err
	}
	defer listener.Close()
	srv := &http.Server{Handler: mcprunner.NewHandler(engine, token), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 225 * time.Second, WriteTimeout: 230 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	select {
	case <-ctx.Done():
		closeCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		return srv.Shutdown(closeCtx)
	case err := <-done:
		return err
	}
}
