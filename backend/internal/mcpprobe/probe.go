// Package mcpprobe performs one MCP operation inside a runner's isolated
// container. Only the validated result may cross the stdout boundary.
package mcpprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

const (
	maxInput  = 20 << 10
	maxOutput = mcpnode.MaxReply
	maxTools  = 100
	timeout   = 8 * time.Second
)

var (
	errProbe   = errors.New("MCP probe failed")
	toolName   = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
	credential = regexp.MustCompile(`(?i)\b(?:bearer\s+[^\s"]+|(?:chb_|chp_|kh_|sk-)[a-z0-9_-]{16,}|(?:api[_-]?key|(?:(?:access|refresh)[_-]?)?token|password|(?:(?:app|client)[_-]?)?secret|authorization)"?\s*[:=]\s*"?[^"\s{}]+)`)
)

type request struct {
	name      string
	arguments json.RawMessage
}

// Run reads {} to list tools, or {"name":"...","arguments":{...}} to call
// one. The runner supplies the transport and executable separately from stdin.
func Run(ctx context.Context, transport, runtime, entrypoint string, in io.Reader, out io.Writer) error {
	return run(ctx, "/app", transport, runtime, entrypoint, in, out)
}

func run(ctx context.Context, root, transport, runtime, entrypoint string, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Pipe I/O can block before the MCP handshake or after it finishes.
	if c, ok := in.(io.Closer); ok {
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
	}
	req, err := readRequest(in)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errProbe
	}
	var data []byte
	switch transport {
	case "stdio":
		data, err = runStdio(ctx, root, runtime, entrypoint, req)
	case "streamable-http":
		// No environment proxy, external URL input, or HTTP redirects.
		base := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
		data, err = exchange(ctx, loopback(ctx, base), req)
	default:
		return errProbe
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || len(data) == 0 || len(data) > maxOutput {
		return errProbe
	}
	if c, ok := out.(io.Closer); ok {
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
	}
	n, err := out.Write(data)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || n != len(data) {
		return errProbe
	}
	return nil
}

func readRequest(in io.Reader) (request, error) {
	b, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil || len(b) > maxInput || !utf8.Valid(b) || !json.Valid(b) {
		return request{}, errProbe
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return request{}, errProbe
	}
	var r request
	for dec.More() {
		key, _ := dec.Token()
		switch key {
		case "name":
			if r.name != "" || dec.Decode(&r.name) != nil || !toolName.MatchString(r.name) {
				return request{}, errProbe
			}
		case "arguments":
			if r.arguments != nil || dec.Decode(&r.arguments) != nil || len(r.arguments) == 0 || r.arguments[0] != '{' {
				return request{}, errProbe
			}
		default:
			return request{}, errProbe
		}
	}
	if (r.name == "") != (r.arguments == nil) {
		return request{}, errProbe
	}
	return r, nil
}

func exchange(ctx context.Context, transport mcp.Transport, req request) ([]byte, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "hub-probe", Version: "1"}, &mcp.ClientOptions{
		Logger: slog.New(slog.DiscardHandler), Capabilities: &mcp.ClientCapabilities{},
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, errProbe
	}
	defer session.Close()
	if req.name == "" {
		return list(ctx, session)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: req.name, Arguments: req.arguments})
	if err != nil || result == nil || result.IsError || result.NeedsInput() {
		return nil, errProbe
	}
	return textResult(result)
}

func list(ctx context.Context, session *mcp.ClientSession) ([]byte, error) {
	tools := []mcpnode.Tool{}
	seen := map[string]bool{}
	params := &mcp.ListToolsParams{}
	total := 0
	for {
		page, err := session.ListTools(ctx, params)
		if err != nil || page == nil || len(tools)+len(page.Tools) > maxTools {
			return nil, errProbe
		}
		for _, t := range page.Tools {
			if t == nil || !toolName.MatchString(t.Name) || seen[t.Name] || credential.MatchString(t.Name) {
				return nil, errProbe
			}
			obj, ok := t.InputSchema.(map[string]any)
			if !ok || obj["type"] != "object" {
				return nil, errProbe
			}
			schema, err := json.Marshal(obj)
			total += len(schema)
			if err != nil || total > maxOutput || credential.Match(schema) {
				return nil, errProbe
			}
			seen[t.Name] = true
			tools = append(tools, mcpnode.Tool{Name: t.Name, InputSchema: schema})
		}
		if page.NextCursor == "" {
			break
		}
		if len(page.Tools) == 0 || len(tools) >= maxTools || len(page.NextCursor) > 4096 || page.NextCursor == params.Cursor {
			return nil, errProbe
		}
		params.Cursor = page.NextCursor
	}
	return json.Marshal(struct {
		Tools []mcpnode.Tool `json:"tools"`
	}{tools})
}

func textResult(result *mcp.CallToolResult) ([]byte, error) {
	var parts []string
	for _, c := range result.Content {
		if t, ok := c.(*mcp.TextContent); ok && t != nil {
			parts = append(parts, t.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" && result.StructuredContent != nil {
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return nil, errProbe
		}
		text = string(raw)
	}
	if text == "" || strings.ContainsRune(text, 0) || credential.MatchString(text) {
		return nil, errProbe
	}
	if utf8.RuneCountInString(text) > 4000 {
		text = string([]rune(text)[:3999]) + "…"
	}
	return json.Marshal(struct {
		Text string `json:"text"`
	}{text})
}
