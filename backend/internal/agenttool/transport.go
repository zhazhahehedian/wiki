package agenttool

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
)

const maxWireBytes = 512 << 10

func New(store Store, protector ports.TokenProtector, origins string) (*Service, error) {
	s := &Service{store: store, protector: protector, origins: map[string]bool{}, transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, MaxResponseHeaderBytes: 64 << 10,
		TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 10 * time.Second, IdleConnTimeout: time.Minute,
	}}
	for _, part := range strings.Split(origins, ",") {
		raw := strings.TrimSpace(part)
		if raw == "" {
			continue
		}
		u, ok := target(raw)
		if !ok || (u.Path != "" && u.Path != "/") {
			return nil, errors.New("invalid AGENT_MCP_TRUSTED_ORIGINS origin")
		}
		s.origins[u.Scheme+"://"+u.Host] = true
	}
	return s, nil
}

func target(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "#\\") ||
		strings.Contains(u.Path, "\\") || u.String() != raw {
		return nil, false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return nil, false
		}
	}
	return u, true
}

func (s *Service) trusted(raw string) bool {
	u, ok := target(raw)
	return ok && s.origins[u.Scheme+"://"+u.Host]
}

type boundTransport struct {
	base            http.RoundTripper
	endpoint, token string
	call            context.Context
}

type limitedBody struct {
	io.Reader
	close func() error
}

func (b limitedBody) Close() error { return b.close() }

func (t boundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Enforce exact destination even if transport behavior changes. Do not
	// propagate incoming cookies, bot credentials, redirects or proxy settings.
	if req.URL.String() != t.endpoint || (req.Host != "" && req.Host != req.URL.Host) {
		return nil, ErrUnavailable
	}
	// The SDK detaches session cleanup from Connect. Bind every operation,
	// including DELETE and body reads, to the caller's total time budget.
	if err := t.call.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(t.call, cancel)
	release := func() { stop(); cancel() }
	r := req.Clone(ctx)
	if t.token != "" {
		r.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		release()
		return nil, err
	}
	if resp.ContentLength > maxWireBytes || (resp.StatusCode >= 300 && resp.StatusCode < 400) {
		release()
		resp.Body.Close()
		return nil, ErrUpstream
	}
	body := resp.Body
	resp.Body = limitedBody{io.LimitReader(body, maxWireBytes), func() error {
		release()
		return body.Close()
	}}
	return resp, nil
}

func (s *Service) callRemote(ctx context.Context, r Record, params map[string]any, token string, current func() error) (string, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "capability-hub", Version: "1"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		Logger: slog.New(slog.DiscardHandler),
	})
	transport := &mcp.StreamableClientTransport{
		Endpoint: r.Endpoint, DisableStandaloneSSE: true, MaxRetries: -1, MaxEventSize: maxWireBytes,
		HTTPClient: &http.Client{
			Timeout: 12 * time.Second, Transport: boundTransport{s.transport, r.Endpoint, token, ctx},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return "", remoteError(ctx)
	}
	if err := current(); err != nil {
		session.Close()
		return "", err
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: r.Name, Arguments: params})
	session.Close()
	if err != nil || result == nil || result.IsError || result.NeedsInput() {
		return "", remoteError(ctx)
	}
	if err := current(); err != nil {
		return "", err
	}
	return resultText(result, token)
}

func remoteError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrUpstream
}

var credentialPattern = regexp.MustCompile(`(?i)\b(?:bearer\s+[A-Za-z0-9._~+/=-]+|(?:chb_|chp_|kh_|sk-)[A-Za-z0-9_-]{16,})`)

func resultText(result *mcp.CallToolResult, token string) (string, error) {
	// Ignore resources, image data, links and protocol metadata. Never send
	// a provider's diagnostics to the model, or follow a URL from a tool.
	var parts []string
	for _, c := range result.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" && result.StructuredContent != nil {
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return "", ErrUpstream
		}
		text = string(raw)
	}
	return sanitizeResult(text, token)
}

func sanitizeResult(text, token string) (string, error) {
	if text == "" {
		return "", ErrUpstream
	}
	if token != "" {
		text = strings.ReplaceAll(text, token, "[redacted]")
	}
	text = credentialPattern.ReplaceAllString(text, "[redacted]")
	if utf8.RuneCountInString(text) > 4000 {
		text = string([]rune(text)[:3999]) + "…"
	}
	return text, nil
}
