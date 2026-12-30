// Package mcpnode defines the narrow control protocol shared by the backend
// and an independent runner. No image, shell, host path or Docker API is exposed.
package mcpnode

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const MaxBundle = 500 << 20
const MaxReply = 512 << 10

type Spec struct {
	ID, SHA256, Transport, Runtime, Entrypoint string
	Revision                                   int64
}
type Tool struct {
	Name        string          `json:"name"`
	InputSchema json.RawMessage `json:"inputSchema"`
}
type Result struct {
	Tools   []Tool `json:"tools,omitempty"`
	Text    string `json:"text,omitempty"`
	Running bool   `json:"running,omitempty"`
	Code    string `json:"code,omitempty"`
}
type Input struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}
type Node interface {
	Request(context.Context, string, Spec, io.Reader) (Result, error)
}

var (
	ErrUnavailable = errors.New("runtime node unavailable")
	ErrInvalid     = errors.New("invalid runtime specification")
	entry          = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9._-]*$")
	digest         = regexp.MustCompile("^[0-9a-f]{64}$")
)

func ValidEntry(runtime, path string) bool {
	if len(path) == 0 || len(path) > 240 {
		return false
	}
	for _, p := range strings.Split(path, "/") {
		if !entry.MatchString(p) {
			return false
		}
	}
	switch runtime {
	case "python":
		return strings.HasSuffix(path, ".py")
	case "node":
		return strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs") || strings.HasSuffix(path, ".cjs")
	case "binary":
		return true
	}
	return false
}
func (s Spec) Valid() bool {
	id, err := uuid.Parse(s.ID)
	return err == nil && id != uuid.Nil && id.String() == s.ID && s.Revision > 0 && digest.MatchString(s.SHA256) && (s.Transport == "streamable-http" || s.Transport == "stdio") && ValidEntry(s.Runtime, s.Entrypoint)
}

type Client struct {
	base, token string
	http        *http.Client
}

func NewClient(endpoint, token string, ca []byte) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return nil, ErrInvalid
	}
	tr := &http.Transport{MaxResponseHeaderBytes: 16 << 10, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: 5 * time.Second}
	var base string
	switch u.Scheme {
	case "unix":
		if u.Host != "" || !strings.HasPrefix(u.Path, "/") || len(ca) != 0 {
			return nil, ErrInvalid
		}
		base = "http://mcp-node"
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, "unix", u.Path)
		}
	case "https":
		if u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
			return nil, ErrInvalid
		}
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		if len(ca) > 0 {
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(ca) {
				return nil, ErrInvalid
			}
			tr.TLSClientConfig.RootCAs = pool
		}
		base = "https://" + u.Host
	default:
		return nil, ErrInvalid
	}
	return &Client{base, token, &http.Client{Transport: tr, Timeout: 4 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) Request(ctx context.Context, action string, s Spec, body io.Reader) (Result, error) {
	var out Result
	if !s.Valid() {
		return out, ErrInvalid
	}
	meta, _ := json.Marshal(s)
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/v1/"+action, body)
	if err != nil {
		return out, ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-Mcp-Spec", base64.RawURLEncoding.EncodeToString(meta))
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, ErrUnavailable
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxReply+1))
	if err != nil || len(raw) > MaxReply || json.Unmarshal(raw, &out) != nil {
		return Result{}, ErrUnavailable
	}
	if resp.StatusCode != 200 || out.Code != "" {
		return out, ErrUnavailable
	}
	return out, nil
}

func Invoke(ctx context.Context, n Node, s Spec, name string, args map[string]any) (string, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(Input{Name: name, Arguments: raw})
	out, err := n.Request(ctx, "call", s, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Text) == "" {
		return "", ErrUnavailable
	}
	return out.Text, nil
}
