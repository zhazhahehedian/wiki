package agentmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
)

type fixtureStore struct {
	Store
	lease    Lease
	released bool
}

func (f *fixtureStore) Save(_ context.Context, _ string, p Profile, cipher []byte) (Profile, error) {
	p.Version++
	f.lease = Lease{ID: "lease", Profile: p, Ciphertext: cipher}
	return p, nil
}

func (f *fixtureStore) Acquire(_ context.Context, id string, _ int32) (Lease, error) {
	if id != f.lease.Profile.ID {
		return Lease{}, ErrNotFound
	}
	f.released = false
	return f.lease, nil
}

func (f *fixtureStore) Release(ctx context.Context, id string) error {
	f.released = id == f.lease.ID && ctx.Err() == nil
	return ctx.Err()
}

func fixture(t *testing.T, origin string) (*Service, *fixtureStore, CreateRequest) {
	t.Helper()
	protector, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	client, err := playground.NewHTTPClient(origin)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixtureStore{}
	in := CreateRequest{
		Name: "测试模型", Model: "test-model", BaseURL: origin + "/v1/", Protocol: "openai",
		MaxConcurrency: 2, APIKey: "fixture-key",
	}
	return New(f, protector, client), f, in
}

func TestProfileValidationAndCiphertextIsolation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("misbound ciphertext reached upstream")
	}))
	defer upstream.Close()
	s, f, in := fixture(t, upstream.URL)
	for _, invalidate := range []func(*CreateRequest){
		func(r *CreateRequest) { r.APIKey = "" },
		func(r *CreateRequest) { r.Protocol = "unsupported" },
		func(r *CreateRequest) { r.Name = strings.Repeat("测", 81) },
		func(r *CreateRequest) { r.Model = "model\nextra" },
		func(r *CreateRequest) { r.MaxConcurrency = 65 },
		func(r *CreateRequest) { r.BaseURL += "?token=secret" },
	} {
		bad := in
		invalidate(&bad)
		if _, err := s.Create(t.Context(), "admin", bad); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid profile accepted", err)
		}
	}
	first, err := s.Create(t.Context(), "admin", in)
	if err != nil || first.BaseURL != upstream.URL+"/v1" {
		t.Fatal("profile normalization", err)
	}
	cipher := f.lease.Ciphertext
	in.Name = "另一个模型"
	second, err := s.Create(t.Context(), "admin", in)
	if err != nil {
		t.Fatal(err)
	}
	f.lease.Ciphertext = cipher
	if _, err := s.Run(t.Context(), second.ID, "规则", "问题", 80); !errors.Is(err, ErrUpstream) || !f.released {
		t.Fatal("cross-profile ciphertext accepted or lease leaked", err)
	}
}

func TestRunPreservesAgentInstructionsAndRejectsPartialResults(t *testing.T) {
	for _, tc := range []struct {
		name, text, end, want string
		wantErr               error
	}{
		{"complete", "答复", "[DONE]", "答复", nil},
		{"upstream error", "partial", `{"error":"fixture-key"}`, "", ErrUpstream},
		{"excessive text", strings.Repeat("a", maxBytes+1), "[DONE]", "", ErrUpstream},
		{"empty response", "", "[DONE]", "", ErrUpstream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []playground.Message
					Tokens   int `json:"max_completion_tokens"`
					Model    string
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.Tokens != 123 || body.Model != "test-model" ||
					len(body.Messages) != 2 || body.Messages[0] != (playground.Message{Role: "system", Content: "规则"}) ||
					body.Messages[1] != (playground.Message{Role: "user", Content: "问题"}) ||
					r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("unexpected upstream call")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: %s\n\n", tc.text, tc.end)
			}))
			defer upstream.Close()
			s, f, in := fixture(t, upstream.URL)
			p, err := s.Create(t.Context(), "admin", in)
			if err != nil {
				t.Fatal(err)
			}
			answer, err := s.Run(t.Context(), p.ID, "规则", "问题", 123)
			if !errors.Is(err, tc.wantErr) || answer != tc.want || !f.released {
				t.Fatal("wrong response, unsafe error, or lease leak", err)
			}
		})
	}
}

func TestCancellationReachesModelAndReleasesLease(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(2 * time.Second):
			t.Error("model request remained active")
		}
	}))
	defer upstream.Close()
	s, f, in := fixture(t, upstream.URL)
	p, err := s.Create(ctx, "admin", in)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := s.Run(ctx, p.ID, "规则", "问题", 123)
	if !errors.Is(err, context.Canceled) || answer != "" || !f.released {
		t.Fatal("cancelled call leaked output or lease", err)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not observe cancellation")
	}
}

func TestAnthropicProfileAndCallerDeadline(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System   string
			Messages []playground.Message
			Tokens   int `json:"max_tokens"`
		}
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "fixture-key" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.System != "规则" || body.Tokens != 456 ||
			len(body.Messages) != 1 || body.Messages[0].Content != "问题" {
			t.Error("incorrect Anthropic model or prompt")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"答复\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer upstream.Close()
	s, f, in := fixture(t, upstream.URL)
	in.Protocol = "anthropic"
	p, err := s.Create(t.Context(), "admin", in)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := s.Run(t.Context(), p.ID, "规则", "问题", 456)
	if err != nil || answer != "答复" || !f.released {
		t.Fatal("Anthropic profile", err)
	}
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	answer, err = s.Run(expired, p.ID, "规则", "问题", 456)
	if !errors.Is(err, ErrTimeout) || answer != "" || !f.released {
		t.Fatal("caller deadline ignored or lease leaked", err)
	}
}
