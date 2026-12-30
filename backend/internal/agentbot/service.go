// Package agentbot issues invoke-only Bearer credentials. A bot ID identifies
// a deployment for management and audit; it is never proof of identity.
package agentbot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	ErrInvalid         = errors.New("invalid bot binding")
	ErrUnauthenticated = errors.New("invalid or expired agent credential")
	ErrForbidden       = errors.New("agent credential management denied")
	ErrNotFound        = errors.New("agent or credential not found")
	ErrConflict        = errors.New("agent or bot credential changed")
	ErrOffline         = errors.New("agent unavailable")

	botIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
)

type IssueRequest struct {
	Name    string `json:"name"`
	Channel string `json:"channel"`
	BotID   string `json:"botId"`
}

type Binding struct {
	ID string `json:"id"`
	IssueRequest
	Prefix     string     `json:"prefix"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

type Issued struct {
	Binding Binding `json:"binding"`
	Token   string  `json:"token"`
}

type Principal struct {
	AgentID, CredentialID, BotID, Channel string
	Version                               int
}

type Store interface {
	List(ctx context.Context, userID, slug string) ([]Binding, error)
	Save(ctx context.Context, userID, slug, previousID string, in IssueRequest, digest []byte, prefix string) (Binding, error)
	Revoke(ctx context.Context, userID, slug, credentialID string) error
	Authenticate(ctx context.Context, slug string, digest []byte) (Principal, error)
	Current(ctx context.Context, p Principal) error
}

type Service struct{ store Store }

func New(store Store) *Service { return &Service{store: store} }

func (s *Service) List(ctx context.Context, userID, slug string) ([]Binding, error) {
	return s.store.List(ctx, userID, slug)
}

func (s *Service) Issue(ctx context.Context, userID, slug string, in IssueRequest) (Issued, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.BotID = strings.TrimSpace(in.BotID)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 80 || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 ||
		(in.Channel != "feishu" && in.Channel != "custom") || !botIDPattern.MatchString(in.BotID) {
		return Issued{}, ErrInvalid
	}
	return s.issue(ctx, userID, slug, "", in)
}

func (s *Service) Rotate(ctx context.Context, userID, slug, credentialID string) (Issued, error) {
	if _, err := uuid.Parse(credentialID); err != nil {
		return Issued{}, ErrNotFound
	}
	return s.issue(ctx, userID, slug, credentialID, IssueRequest{})
}

func (s *Service) issue(ctx context.Context, userID, slug, previousID string, in IssueRequest) (Issued, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Issued{}, err
	}
	token := "chb_" + base64.RawURLEncoding.EncodeToString(random[:])
	hash := sha256.Sum256([]byte(token))
	binding, err := s.store.Save(ctx, userID, slug, previousID, in, hash[:], token[:12])
	if err != nil {
		return Issued{}, err
	}
	return Issued{Binding: binding, Token: token}, nil
}

func (s *Service) Revoke(ctx context.Context, userID, slug, credentialID string) error {
	if _, err := uuid.Parse(credentialID); err != nil {
		return ErrNotFound
	}
	return s.store.Revoke(ctx, userID, slug, credentialID)
}

func (s *Service) Authenticate(ctx context.Context, slug, token string) (Principal, error) {
	if len(token) != 47 || !strings.HasPrefix(token, "chb_") {
		return Principal{}, ErrUnauthenticated
	}
	hash := sha256.Sum256([]byte(token))
	return s.store.Authenticate(ctx, slug, hash[:])
}

// Current rechecks the original credential before releasing model output.
func (s *Service) Current(ctx context.Context, p Principal) error {
	return s.store.Current(ctx, p)
}
