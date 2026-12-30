package agentbot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type botStore struct {
	Store
	digest     []byte
	previousID string
	binding    Binding
	err        error
}

func (b *botStore) Save(_ context.Context, _, _, previousID string, in IssueRequest, digest []byte, prefix string) (Binding, error) {
	b.previousID = previousID
	b.digest = digest
	if previousID == "" {
		b.binding.IssueRequest = in
	}
	b.binding.ID = uuid.NewString()
	b.binding.Prefix = prefix
	return b.binding, b.err
}

func (b *botStore) Authenticate(_ context.Context, slug string, digest []byte) (Principal, error) {
	if slug != "parts" || !bytes.Equal(digest, b.digest) {
		return Principal{}, ErrUnauthenticated
	}
	return Principal{CredentialID: b.binding.ID}, nil
}

func TestIssueAndRotateAgentBot(t *testing.T) {
	ctx := t.Context()
	store := new(botStore)
	s := New(store)
	in := IssueRequest{Channel: "feishu", BotID: " cli_abc ", Name: "  备件助手 "}
	issued, err := s.Issue(ctx, "owner", "parts", in)
	if err != nil || issued.Binding.BotID != "cli_abc" || issued.Binding.Name != "备件助手" {
		t.Fatal("issue or normalization failed", err)
	}
	digest := sha256.Sum256([]byte(issued.Token))
	if !bytes.Equal(store.digest, digest[:]) || len(issued.Token) != 47 || issued.Binding.Prefix != issued.Token[:12] {
		t.Fatal("credential was not stored as a digest plus display prefix")
	}
	raw, err := json.Marshal(issued.Binding)
	if err != nil || strings.Contains(string(raw), issued.Token) || !strings.Contains(string(raw), `"botId":"cli_abc"`) {
		t.Fatal("unsafe or malformed binding metadata")
	}
	if p, err := s.Authenticate(ctx, "parts", issued.Token); err != nil || p.CredentialID != issued.Binding.ID {
		t.Fatal("fresh token rejected", err)
	}
	if _, err = s.Authenticate(ctx, "another", issued.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("wrong Agent accepted binding")
	}
	next, err := s.Rotate(ctx, "owner", "parts", issued.Binding.ID)
	if err != nil || store.previousID != issued.Binding.ID || next.Token == issued.Token {
		t.Fatal("rotation must replace only the chosen credential", err)
	}
	if _, err = s.Authenticate(ctx, "parts", issued.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("old token accepted after rotation")
	}
	store.err = ErrConflict
	if failed, err := s.Issue(ctx, "owner", "parts", in); !errors.Is(err, ErrConflict) || failed.Token != "" {
		t.Fatal("failed write exposed token")
	}
}

func TestRejectInvalidBotInputBeforeStorage(t *testing.T) {
	s := New(nil)
	for _, in := range []IssueRequest{
		{Channel: "feishu", BotID: "cli_a", Name: " "},
		{Channel: "feishu", BotID: "cli_a", Name: "a\nb"},
		{Channel: "custom", BotID: "cli_a", Name: strings.Repeat("字", 81)},
		{Channel: "feishu", BotID: "", Name: "机器人"},
		{Channel: "feishu", BotID: "cli_a/other", Name: "机器人"},
		{Channel: "webhook", BotID: "cli_a", Name: "机器人"},
		{Channel: "custom", BotID: strings.Repeat("a", 129), Name: "机器人"},
	} {
		if _, err := s.Issue(t.Context(), "owner", "parts", in); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid bot", err)
		}
	}
	if _, err := s.Rotate(t.Context(), "owner", "parts", ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("empty rotation ID must not be treated as issuance")
	}
	if err := s.Revoke(t.Context(), "owner", "parts", "invalid"); !errors.Is(err, ErrNotFound) {
		t.Fatal("malformed revocation ID accepted")
	}
	for _, token := range []string{"", "chb_short", "chp_" + strings.Repeat("x", 43)} {
		if _, err := s.Authenticate(t.Context(), "parts", token); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal("accepted invalid or unrelated credential")
		}
	}
}
