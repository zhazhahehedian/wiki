// Package agentmodel manages platform-owned model profiles for hosted Agents.
package agentmodel

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
)

var (
	ErrInvalid   = errors.New("invalid model profile or request")
	ErrNotFound  = errors.New("model profile not found")
	ErrConflict  = errors.New("duplicate or stale model profile")
	ErrForbidden = errors.New("model profile administration forbidden")
	ErrDisabled  = errors.New("model profile disabled")
	ErrBusy      = errors.New("model concurrency limit reached")
	ErrUpstream  = errors.New("model response unavailable")
	ErrTimeout   = errors.New("model response timed out")
)

const (
	runTimeout = 50 * time.Second
	maxBytes   = 256 * 1024
)

type Profile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	BaseURL        string `json:"baseUrl,omitempty"`
	Model          string `json:"model"`
	MaxConcurrency int    `json:"maxConcurrency"`
	Enabled        bool   `json:"enabled"`
	Version        int64  `json:"version"`
}

type CreateRequest struct {
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	BaseURL        string `json:"baseUrl"`
	Model          string `json:"model"`
	APIKey         string `json:"apiKey"`
	MaxConcurrency int    `json:"maxConcurrency"`
}

// A different model or destination requires a new profile and Agent review.
type UpdateRequest struct {
	Enabled        *bool  `json:"enabled"`
	MaxConcurrency int    `json:"maxConcurrency"`
	APIKey         string `json:"apiKey"`
	Version        int64  `json:"version"`
}

type Lease struct {
	ID         string  `json:"-"`
	Profile    Profile `json:"-"`
	Ciphertext []byte  `json:"-"`
}

type Store interface {
	List(context.Context) ([]Profile, error)
	Get(context.Context, string) (Profile, error)
	// Save must verify the actor's admin role and audit atomically. Version
	// zero inserts a new profile. A nil key on update retains the current key.
	Save(context.Context, string, Profile, []byte) (Profile, error)
	Acquire(context.Context, string, int32) (Lease, error)
	Release(context.Context, string) error
}

type Service struct {
	store  Store
	client *playground.Client
}

func New(store Store, protector ports.TokenProtector, client *http.Client) *Service {
	return &Service{store: store, client: playground.NewClient(protector, client)}
}

func (s *Service) List(ctx context.Context) ([]Profile, error) {
	return s.store.List(ctx)
}

func (p Profile) principal() string {
	// This namespace cannot collide with a personal playground user UUID.
	return "agent-model:" + p.ID + ":" + p.Model
}

func (s *Service) Create(ctx context.Context, actorID string, in CreateRequest) (Profile, error) {
	name, model := strings.TrimSpace(in.Name), strings.TrimSpace(in.Model)
	base, err := playground.NormalizeBaseURL(in.BaseURL, in.Protocol)
	if err != nil || in.Protocol == "" || len(base) > 2048 ||
		name == "" || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		model == "" || len(model) > 200 || strings.IndexFunc(model, unicode.IsControl) >= 0 ||
		in.MaxConcurrency < 1 || in.MaxConcurrency > 64 {
		return Profile{}, ErrInvalid
	}
	p := Profile{
		ID: uuid.NewString(), Name: name, Model: model, Protocol: in.Protocol, BaseURL: base,
		MaxConcurrency: in.MaxConcurrency, Enabled: true,
	}
	return s.save(ctx, actorID, p, in.APIKey)
}

func (s *Service) Update(ctx context.Context, actorID, id string, in UpdateRequest) (Profile, error) {
	if in.Version < 1 || in.Enabled == nil || in.MaxConcurrency < 1 || in.MaxConcurrency > 64 {
		return Profile{}, ErrInvalid
	}
	p, err := s.store.Get(ctx, id)
	if err != nil {
		return Profile{}, err
	}
	if p.Version != in.Version {
		return Profile{}, ErrConflict
	}
	p.Enabled, p.MaxConcurrency = *in.Enabled, in.MaxConcurrency
	return s.save(ctx, actorID, p, in.APIKey)
}

func (s *Service) save(ctx context.Context, actorID string, p Profile, key string) (Profile, error) {
	var ciphertext []byte
	if p.Version == 0 || key != "" {
		var err error
		ciphertext, err = s.client.EncryptKey(p.principal(), p.Protocol, p.BaseURL, key)
		if errors.Is(err, playground.ErrInvalid) {
			return Profile{}, ErrInvalid
		}
		if err != nil {
			return Profile{}, err
		}
	}
	return s.store.Save(ctx, actorID, p, ciphertext)
}

// Run performs one bounded call. No partial text escapes a failed stream.
func (s *Service) Run(ctx context.Context, profileID, instructions, input string, maxTokens int) (string, error) {
	return s.Chat(ctx, profileID, instructions, input, maxTokens, nil, nil, nil)
}

func (s *Service) Chat(ctx context.Context, profileID, instructions, input string, maxTokens int, history []playground.Message, tools []Function, call Executor) (string, error) {
	if maxTokens < 1 || maxTokens > playground.MaxOutputTokens || len(instructions)+len(input) > maxBytes ||
		strings.TrimSpace(instructions) == "" || strings.TrimSpace(input) == "" {
		return "", ErrInvalid
	}
	size := len(instructions) + len(input)
	for i, msg := range history {
		size += len(msg.Content)
		if (i%2 == 0 && msg.Role != "user") || (i%2 != 0 && msg.Role != "assistant") {
			return "", ErrInvalid
		}
	}
	if size > maxBytes || len(history) > 20 || len(history)%2 != 0 {
		return "", ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	// The lease outlives the hard deadline and self-recovers on process loss.
	lease, err := s.store.Acquire(ctx, profileID, int32(runTimeout/time.Second)+10)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", ErrTimeout
		}
		return "", err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		_ = s.store.Release(cleanup, lease.ID)
	}()
	p := lease.Profile
	connection := playground.Connection{
		UserID: p.principal(), Protocol: p.Protocol, BaseURL: p.BaseURL,
		Models: []string{p.Model}, Ciphertext: lease.Ciphertext,
	}
	messages := []playground.Message{{Role: "system", Content: instructions}}
	messages = append(messages, history...)
	messages = append(messages, playground.Message{Role: "user", Content: input})
	if len(tools) > 0 {
		output, err := s.orchestrate(ctx, connection, p.Model, messages, maxTokens, tools, call)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, playground.ErrTimeout) {
			return "", ErrTimeout
		}
		return output, err
	}
	request := playground.ChatRequest{
		Model: p.Model, MaxTokens: &maxTokens,
		Messages: messages,
	}
	var output strings.Builder
	err = s.client.StreamConnection(ctx, connection, request, func(delta string) error {
		if output.Len()+len(delta) > maxBytes {
			return ErrUpstream
		}
		_, err := output.WriteString(delta)
		return err
	})
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return "", context.Canceled
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, playground.ErrTimeout):
		return "", ErrTimeout
	case err != nil || strings.TrimSpace(output.String()) == "":
		return "", ErrUpstream
	default:
		return output.String(), nil
	}
}
