package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

// verify.sh provisions its own local node and images. Never use the platform's
// credentials or infer a remote address from the backend's environment.
func verify() error {
	addr := os.Getenv("MCP_RUNNER_LISTEN")
	if !strings.HasPrefix(addr, "unix:///") {
		return mcpnode.ErrInvalid
	}
	n, err := mcpnode.NewClient(addr, os.Getenv("MCP_RUNNER_TOKEN"), nil)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	for _, tr := range []string{"stdio", "streamable-http"} {
		if err := checkSample(ctx, n, tr); err != nil {
			return fmt.Errorf("%s: %w", tr, err)
		}
		fmt.Println("PASS", tr, "deploy → stock 16 → location A-01 → stop / blocked → start → restart → remove")
	}
	return nil
}

func checkSample(ctx context.Context, node mcpnode.Node, transport string) (err error) {
	raw, err := os.ReadFile("examples/warehouse-" + transport + ".zip")
	if err != nil {
		return err
	}
	spec := mcpnode.Spec{ID: uuid.NewString(), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Transport: transport, Runtime: "binary", Entrypoint: "server"}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		spec.Revision++
		if _, e := node.Request(clean, "remove", spec, nil); e != nil {
			err = errors.Join(err, fmt.Errorf("remove hub-mcp-%s: %w", spec.ID, e))
		}
	}()
	for _, action := range []string{"deploy", "stop", "start", "restart"} {
		spec.Revision++
		var body io.Reader
		if action == "deploy" {
			body = bytes.NewReader(raw)
		}
		out, e := node.Request(ctx, action, spec, body)
		if e != nil {
			return fmt.Errorf("%s (%s): %w", action, out.Code, e)
		}
		status, e := node.Request(ctx, "status", spec, nil)
		if e != nil || status.Running != (action != "stop") {
			return fmt.Errorf("%s: unexpected container state", action)
		}
		if action == "stop" {
			out, e = node.Request(ctx, "call", spec, strings.NewReader(`{"name":"stock","arguments":{"sku":"A"}}`))
			if e == nil || (out.Code != "stopped" && out.Code != "stale") {
				return errors.New("call after stop was not explicitly rejected")
			}
			continue
		}
		if !out.Running || len(out.Tools) != 2 {
			return fmt.Errorf("%s: unexpected tools/list", action)
		}
		for _, test := range []struct{ name, want string }{{"stock", "库存 16"}, {"location", "库位 A-01"}} {
			got, e := mcpnode.Invoke(ctx, node, spec, test.name, map[string]any{"sku": "A"})
			if e != nil || got != test.want {
				return fmt.Errorf("%s: %s returned unexpected result", action, test.name)
			}
		}
	}
	return nil
}
