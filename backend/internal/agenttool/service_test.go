package agenttool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
)

type toolFixture struct {
	Store
	record Record
	key    []byte
	valid  atomic.Bool
}

func (f *toolFixture) Resolve(context.Context, string, []Ref) ([]Record, error) {
	if !f.valid.Load() {
		return nil, ErrUnavailable
	}
	return []Record{f.record}, nil
}

func (f *toolFixture) Save(_ context.Context, _ string, _ Ref, _ bool, _ int64, key func(Record) ([]byte, error)) error {
	cipher, err := key(f.record)
	if err == nil {
		f.key = cipher
		f.record.Enabled = true
		f.record.Revision++
	}
	return err
}

func (f *toolFixture) Key(context.Context, Ref, int64) ([]byte, error) { return f.key, nil }

func fixture(t *testing.T, origin string) (*Service, *toolFixture) {
	t.Helper()
	p, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &toolFixture{record: Record{
		Tool:     Tool{Ref: Ref{VersionID: uuid.NewString(), Name: "stock"}, AuthScheme: "bearer"},
		Endpoint: origin + "/mcp", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"],"additionalProperties":false}`),
	}}
	f.valid.Store(true)
	s, err := New(f, p, origin)
	if err != nil {
		t.Fatal(err)
	}
	return s, f
}

func TestMCPAdmissionAndBoundKey(t *testing.T) {
	s, f := fixture(t, "https://example.test")
	for _, endpoint := range []string{
		"http://example.test/mcp", "https://example.test.evil/mcp", "https://example.test:8081/mcp",
		"https://user:pass@example.test/mcp", "https://example.test/mcp?token=ignored",
		"https://example.test/mcp#part", "https://example.test/a/../mcp", "file:///tmp/mcp",
	} {
		if s.trusted(endpoint) {
			t.Error("unexpected destination", endpoint)
		}
	}
	if _, err := New(f, s.protector, f.record.Endpoint); err == nil {
		t.Fatal("an endpoint is not an origin")
	}
	on := true
	req := SetRequest{Ref: f.record.Ref, Enabled: &on, Bearer: "test-bearer"}
	if err := s.Set(t.Context(), "admin", req); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing confirmation", err)
	}
	req.ReadOnly = true
	if err := s.Set(t.Context(), "admin", req); err != nil || bytes.Contains(f.key, []byte(req.Bearer)) {
		t.Fatal("failed to protect key", err)
	}
	swap := f.record
	swap.Endpoint += "/another"
	if _, err := s.token(t.Context(), swap); !errors.Is(err, ErrUnavailable) {
		t.Fatal("ciphertext reused for changed destination", err)
	}
	swap = f.record
	swap.Name = "other"
	if _, err := s.token(t.Context(), swap); !errors.Is(err, ErrUnavailable) {
		t.Fatal("ciphertext reused for another tool", err)
	}
}

func TestMCPArgumentAndResultBounds(t *testing.T) {
	_, f := fixture(t, "https://example.test")
	for _, data := range []string{`{"id":1.5}`, `{"id":1,"extra":true}`, `{}`, `null`, `{}{}`, strings.Repeat(" ", 16<<10) + `{"id":1}`} {
		if _, err := arguments(f.record.InputSchema, []byte(data)); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid argument accepted", err)
		}
	}
	args, err := arguments(f.record.InputSchema, []byte(`{"id":9007199254740993}`))
	if err != nil || args["id"] != int64(9007199254740993) {
		t.Fatal("integer precision lost", err)
	}
	external := json.RawMessage(`{"type":"object","$ref":"https://invalid.example/schema"}`)
	if _, err := schemaValidator(external); !errors.Is(err, ErrInvalid) {
		t.Fatal("external schema accepted", err)
	}
	secret := "test-bearer"
	output, err := resultText(&mcp.CallToolResult{StructuredContent: map[string]any{
		"a": secret, "b": "Bearer private-credential", "c": strings.Repeat("字", 5000),
	}}, secret)
	if err != nil || strings.Contains(output, secret) || strings.Contains(output, "private-credential") ||
		!utf8.ValidString(output) || utf8.RuneCountInString(output) > 4000 {
		t.Fatal("unbounded or unsafe result", err)
	}
}

func TestMCPCancellationStopsNetworkRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		cancel()
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(2 * time.Second):
			t.Error("provider did not see cancellation")
		}
	}))
	defer remote.Close()
	s, f := fixture(t, remote.URL)
	f.record.AuthScheme, f.record.Enabled, f.record.Revision = "none", true, 1
	if out, err := s.Call(ctx, "agent", f.record.Ref, []byte(`{"id":1}`)); !errors.Is(err, context.Canceled) || out != "" {
		t.Fatal("canceled MCP call", err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("MCP request remained active")
	}
}

func TestMCPRejectsRedirectEvenWithinOrigin(t *testing.T) {
	var visits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visits.Add(1)
		if r.URL.Path != "/mcp" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	s, f := fixture(t, server.URL)
	on := true
	if err := s.Set(t.Context(), "admin", SetRequest{Ref: f.record.Ref, Enabled: &on, ReadOnly: true, Bearer: "test"}); err != nil {
		t.Fatal(err)
	}
	answer, err := s.Call(t.Context(), "agent", f.record.Ref, []byte(`{"id":1}`))
	// The SDK may try both server/discover and initialize at /mcp.
	if !errors.Is(err, ErrUpstream) || answer != "" || visits.Load() < 1 {
		t.Fatal("unexpected redirect behavior", err, visits.Load())
	}
}

func TestMCPRecheckAfterCall(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	var revoke atomic.Bool
	var fixtureStore *toolFixture
	server.AddTool(&mcp.Tool{Name: "stock", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if revoke.Load() {
			fixtureStore.valid.Store(false)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "stock result"}}}, nil
	})
	remote := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}))
	defer remote.Close()
	s, f := fixture(t, remote.URL)
	fixtureStore = f
	f.record.AuthScheme, f.record.Enabled, f.record.Revision = "none", true, 1
	ref := f.record.Ref
	args := json.RawMessage(`{"id":1}`)
	if answer, err := s.Call(t.Context(), "agent", ref, args); err != nil || answer != "stock result" {
		t.Fatal("MCP request failed", err)
	}
	revoke.Store(true)
	if answer, err := s.Call(t.Context(), "agent", ref, args); !errors.Is(err, ErrUnavailable) || answer != "" {
		t.Fatal("revoked result escaped", err)
	}
}
