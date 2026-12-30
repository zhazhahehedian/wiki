package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func TestAgentModelsIntegration(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, user := uuid.NewString(), uuid.NewString()
	for _, id := range []string{admin, user} {
		_, err := pool.Exec(ctx, `WITH u AS (INSERT INTO users(id) VALUES ($1) RETURNING id)
			INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
			SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour' FROM u`, id)
		check(err)
	}
	check(repo.NewRegistryRepository(pool).BootstrapAdmin(ctx, "ou_"+admin))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rotated-fixture-key" {
			t.Error("model key did not rotate")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	client, err := playground.NewHTTPClient(upstream.URL)
	check(err)
	protector, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{1}, 32))
	check(err)
	store := repo.NewAgentModels(pool)
	s := agentmodel.New(store, protector, client)
	in := agentmodel.CreateRequest{
		Name: "模型 A", Protocol: "openai", BaseURL: upstream.URL, Model: "fixture",
		APIKey: "initial-fixture-key", MaxConcurrency: 1,
	}
	if _, err := s.Create(ctx, user, in); !errors.Is(err, agentmodel.ErrForbidden) {
		t.Fatal("non-admin created profile", err)
	}
	p, err := s.Create(ctx, admin, in)
	check(err)
	if _, err := s.Create(ctx, admin, in); !errors.Is(err, agentmodel.ErrConflict) {
		t.Fatal("duplicate name accepted", err)
	}
	in.Name = "模型 B"
	other, err := s.Create(ctx, admin, in)
	check(err)
	profiles, err := s.List(ctx)
	check(err)
	b, err := json.Marshal(profiles)
	check(err)
	if len(profiles) != 2 || bytes.Contains(b, []byte("key")) || bytes.Contains(b, []byte("ciphertext")) {
		t.Fatal("unsafe model metadata")
	}

	// Two repository instances contend for the same slot. Keep the winning
	// lease open until all competitors have finished and check profile isolation.
	type result struct {
		lease agentmodel.Lease
		err   error
	}
	start, outcomes := make(chan struct{}), make(chan result, 8)
	for i := range cap(outcomes) {
		r := store
		if i%2 == 1 {
			r = repo.NewAgentModels(pool)
		}
		go func() {
			<-start
			l, err := r.Acquire(ctx, p.ID, 60)
			outcomes <- result{l, err}
		}()
	}
	close(start)
	var first agentmodel.Lease
	var wins int
	for range cap(outcomes) {
		o := <-outcomes
		if o.err == nil {
			first = o.lease
			wins++
		} else if !errors.Is(o.err, agentmodel.ErrBusy) {
			t.Error("unexpected lease error", o.err)
		}
	}
	if wins != 1 || bytes.Contains(first.Ciphertext, []byte(in.APIKey)) {
		t.Fatal("unexpected lease wins or unencrypted key", wins)
	}
	isolated, err := store.Acquire(ctx, other.ID, 60)
	check(err)
	check(store.Release(ctx, isolated.ID))
	_, err = pool.Exec(ctx, `UPDATE agent_model_leases SET expires_at=now()-interval '1 second' WHERE id=$1`, first.ID)
	check(err)
	replacement, err := store.Acquire(ctx, p.ID, 60)
	check(err)
	check(store.Release(ctx, first.ID))
	if _, err := store.Acquire(ctx, p.ID, 60); !errors.Is(err, agentmodel.ErrBusy) {
		t.Fatal("expired lease displaced newer request", err)
	}
	check(store.Release(ctx, replacement.ID))

	enabled := true
	update := agentmodel.UpdateRequest{Version: p.Version, Enabled: &enabled, MaxConcurrency: 2, APIKey: "rotated-fixture-key"}
	if _, err := s.Update(ctx, user, p.ID, update); !errors.Is(err, agentmodel.ErrForbidden) {
		t.Fatal("non-admin rotated key", err)
	}
	rotated, err := s.Update(ctx, admin, p.ID, update)
	check(err)
	if _, err := s.Update(ctx, admin, p.ID, update); !errors.Is(err, agentmodel.ErrConflict) {
		t.Fatal("stale update", err)
	}
	enabled, update.Version, update.APIKey = false, rotated.Version, ""
	disabled, err := s.Update(ctx, admin, p.ID, update)
	check(err)
	if _, err := s.Run(ctx, p.ID, "test", "test", 100); !errors.Is(err, agentmodel.ErrDisabled) {
		t.Fatal("disabled profile accepted a request", err)
	}
	enabled, update.Version = true, disabled.Version
	_, err = s.Update(ctx, admin, p.ID, update)
	check(err)
	output, err := s.Run(ctx, p.ID, "test", "test", 100)
	if err != nil || output != "ok" {
		t.Fatal("rotated key was not preserved", err)
	}
	var mutations, rotations, leaks, leases int
	check(pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER(WHERE detail->>'key_rotated'='true'),
		count(*) FILTER(WHERE detail::text LIKE '%fixture-key%'), (SELECT count(*) FROM agent_model_leases)
		FROM audit_log WHERE target_type='agent_model' AND target_id=$1 AND actor_open_id=$2`, p.ID, "ou_"+admin).
		Scan(&mutations, &rotations, &leaks, &leases))
	if mutations != 4 || rotations != 1 || leaks != 0 || leases != 0 {
		t.Fatal("profile audit or outstanding leases", mutations, rotations, leaks, leases)
	}
}
