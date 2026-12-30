// Package agenttool exposes only explicitly admitted, published, read-only MCP
// tools to managed Agents. Neither callers nor models supply a target URL.
package agenttool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

var (
	ErrInvalid     = errors.New("invalid MCP tool configuration or arguments")
	ErrForbidden   = errors.New("MCP tool administration forbidden")
	ErrUnavailable = errors.New("MCP tool unavailable or grant changed")
	ErrConflict    = errors.New("MCP tool grant revision conflict")
	ErrUpstream    = errors.New("MCP call failed")
	toolName       = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
	bearerToken    = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

type Ref struct {
	VersionID string `json:"versionId"`
	Name      string `json:"name"`
}

func (r Ref) Valid() bool {
	id, err := uuid.Parse(r.VersionID)
	return err == nil && id != uuid.Nil && id.String() == r.VersionID && toolName.MatchString(r.Name)
}

type Tool struct {
	Ref
	Slug        string `json:"slug"`
	ServiceName string `json:"serviceName"`
	EndpointURL string `json:"endpoint,omitempty"`
	Hosted      bool   `json:"hosted,omitempty"`
	Version     string `json:"version"`
	Description string `json:"description"`
	AuthScheme  string `json:"authScheme"`
	Enabled     bool   `json:"enabled"`
	Trusted     bool   `json:"trusted"`
	Revision    int64  `json:"revision"`
}

type Definition struct {
	Ref
	Revision    int64           `json:"revision"`
	Slug        string          `json:"slug"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type SetRequest struct {
	Ref
	Revision int64  `json:"revision"`
	Enabled  *bool  `json:"enabled"`
	ReadOnly bool   `json:"readOnly"`
	Bearer   string `json:"bearer"`
}

type Record struct {
	Tool
	Instance    mcpnode.Spec    `json:"-"`
	Endpoint    string          `json:"-"`
	InputSchema json.RawMessage `json:"-"`
}

type Store interface {
	Catalog(ctx context.Context, user string) (records []Record, admin bool, err error)
	// Save must verify the admin role and lock the publication before asking
	// for a key. Revocation must remain possible after losing trust or going offline.
	Save(ctx context.Context, user string, ref Ref, enabled bool, revision int64, key func(Record) ([]byte, error)) error
	Resolve(ctx context.Context, agentID string, refs []Ref) ([]Record, error)
	Key(ctx context.Context, ref Ref, revision int64) ([]byte, error)
}

type Service struct {
	node      mcpnode.Node
	store     Store
	protector ports.TokenProtector
	origins   map[string]bool
	transport http.RoundTripper
}

func (s *Service) WithNode(n mcpnode.Node) *Service { s.node = n; return s }

func (s *Service) allowed(r Record) bool {
	if r.Hosted {
		return s.node != nil && r.Endpoint == "" && r.AuthScheme == "none" && r.Instance.Valid()
	}
	return s.trusted(r.Endpoint)
}

func (s *Service) List(ctx context.Context, userID string) ([]Tool, error) {
	rows, admin, err := s.store.Catalog(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Tool, 0, len(rows))
	for _, r := range rows {
		r.Trusted = s.allowed(r)
		if admin && r.Trusted {
			r.Tool.EndpointURL = r.Endpoint
		}
		if admin || (r.Enabled && r.Trusted) {
			out = append(out, r.Tool)
		}
	}
	return out, nil
}

type secret struct {
	Ref
	Endpoint string
	Token    string
}

func (s *Service) Set(ctx context.Context, userID string, in SetRequest) error {
	if !in.Ref.Valid() || in.Enabled == nil || in.Revision < 0 ||
		(*in.Enabled && !in.ReadOnly) || (!*in.Enabled && (in.Revision == 0 || in.Bearer != "")) {
		return ErrInvalid
	}
	return s.store.Save(ctx, userID, in.Ref, *in.Enabled, in.Revision, func(r Record) ([]byte, error) {
		if !s.allowed(r) {
			return nil, ErrUnavailable
		}
		if _, err := schemaValidator(r.InputSchema); err != nil {
			return nil, err
		}
		if r.AuthScheme == "none" && in.Bearer == "" {
			return nil, nil
		}
		token := strings.TrimSpace(in.Bearer)
		if r.AuthScheme != "bearer" || len(token) > 8192 || !bearerToken.MatchString(token) {
			return nil, ErrInvalid
		}
		data, _ := json.Marshal(secret{r.Ref, r.Endpoint, token})
		return s.protector.Encrypt(string(data))
	})
}

func (s *Service) token(ctx context.Context, r Record) (string, error) {
	if r.AuthScheme == "none" {
		return "", nil
	}
	ciphertext, err := s.store.Key(ctx, r.Ref, r.Revision)
	if err != nil {
		return "", err
	}
	data, err := s.protector.Decrypt(ciphertext)
	var key secret
	if err != nil || json.Unmarshal([]byte(data), &key) != nil || key.Ref != r.Ref ||
		key.Endpoint != r.Endpoint || !bearerToken.MatchString(key.Token) {
		return "", ErrUnavailable
	}
	return key.Token, nil
}

func (s *Service) resolve(ctx context.Context, agentID string, refs []Ref) ([]Record, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if len(refs) > 8 {
		return nil, ErrInvalid
	}
	seen := map[Ref]bool{}
	for _, ref := range refs {
		if !ref.Valid() || seen[ref] {
			return nil, ErrInvalid
		}
		seen[ref] = true
	}
	rows, err := s.store.Resolve(ctx, agentID, refs)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(refs) {
		return nil, ErrUnavailable
	}
	for i, r := range rows {
		if r.Ref != refs[i] || !r.Enabled || !s.allowed(r) || (r.AuthScheme != "none" && r.AuthScheme != "bearer") {
			return nil, ErrUnavailable
		}
	}
	return rows, nil
}

func (s *Service) Resolve(ctx context.Context, agentID string, refs []Ref) ([]Definition, error) {
	rows, err := s.resolve(ctx, agentID, refs)
	if err != nil {
		return nil, err
	}
	out := make([]Definition, 0, len(rows))
	for _, r := range rows {
		out = append(out, Definition{Ref: r.Ref, Revision: r.Revision, Slug: r.Slug, Description: r.Description, InputSchema: r.InputSchema})
	}
	return out, nil
}

func schemaValidator(raw json.RawMessage) (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	if json.Unmarshal(raw, &schema) != nil || schema.Type != "object" {
		return nil, ErrInvalid
	}
	// No Loader: resolving the published schema must never contact other URLs.
	v, err := schema.Resolve(nil)
	if err != nil {
		return nil, ErrInvalid
	}
	return v, nil
}

func arguments(schema, raw json.RawMessage) (map[string]any, error) {
	if len(raw) > 16<<10 || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, ErrInvalid
	}
	validator, err := schemaValidator(schema)
	if err != nil {
		return nil, err
	}
	// Send exactly the validated map (no duplicate keys or rounded IDs).
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var args map[string]any
	if d.Decode(&args) != nil || args == nil {
		return nil, ErrInvalid
	}
	if _, err := normalizeNumbers(args, 0); err != nil || validator.Validate(args) != nil {
		return nil, ErrInvalid
	}
	return args, nil
}

// jsonschema-go v0.4.3 treats json.Number as a string for "type". Normalize
// recursively, retaining exact int64 identifiers instead of rounding via float64.
func normalizeNumbers(value any, depth int) (any, error) {
	if depth > 64 {
		return nil, ErrInvalid
	}
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			return v.Float64()
		}
		return v.Int64()
	case map[string]any:
		for key, val := range v {
			n, err := normalizeNumbers(val, depth+1)
			if err != nil {
				return nil, err
			}
			v[key] = n
		}
	case []any:
		for i, val := range v {
			n, err := normalizeNumbers(val, depth+1)
			if err != nil {
				return nil, err
			}
			v[i] = n
		}
	}
	return value, nil
}

func (s *Service) Call(ctx context.Context, agentID string, ref Ref, args json.RawMessage) (string, error) {
	return s.call(ctx, agentID, ref, 0, args)
}

// CallPinned refuses a grant change between building the model context and
// dispatching the model's tool request. Never rely on model-supplied metadata.
func (s *Service) CallPinned(ctx context.Context, agentID string, def Definition, args json.RawMessage) (string, error) {
	if def.Revision < 1 {
		return "", ErrInvalid
	}
	return s.call(ctx, agentID, def.Ref, def.Revision, args)
}

func (s *Service) call(ctx context.Context, agentID string, ref Ref, revision int64, args json.RawMessage) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	refs := []Ref{ref}
	rows, err := s.resolve(ctx, agentID, refs)
	if err != nil {
		return "", err
	}
	r := rows[0]
	if revision != 0 && r.Revision != revision {
		return "", ErrUnavailable
	}
	params, err := arguments(r.InputSchema, args)
	if err != nil {
		return "", err
	}
	token, err := s.token(ctx, r)
	if err != nil {
		return "", err
	}
	// Recheck visibility, active version and grant revision immediately before
	// the actual tools/call and before returning any output to the model.
	current := func() error {
		now, err := s.resolve(ctx, agentID, refs)
		if err != nil {
			return err
		}
		if now[0].Revision != r.Revision || now[0].Endpoint != r.Endpoint || now[0].Instance != r.Instance {
			return ErrUnavailable
		}
		return nil
	}
	if r.Hosted {
		if err := current(); err != nil {
			return "", err
		}
		result, err := mcpnode.Invoke(ctx, s.node, r.Instance, r.Name, params)
		if err != nil {
			return "", remoteError(ctx)
		}
		if err := current(); err != nil {
			return "", err
		}
		return sanitizeResult(result, "")
	}
	return s.callRemote(ctx, r, params, token, current)
}
