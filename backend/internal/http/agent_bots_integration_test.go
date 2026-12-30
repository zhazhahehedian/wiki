package http

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/agentbot"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func TestAgentBotsIntegration(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx := registry.WithRequestID(t.Context(), "bot-grant-test")
	bots := agentbot.New(repo.NewAgentBots(pool))
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	owner, admin, reviewer := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, user := range []string{owner, admin, reviewer} {
		exec(`WITH u AS (INSERT INTO users(id) VALUES($1) RETURNING id)
			INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
			SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour' FROM u`, user)
	}
	exec(`INSERT INTO platform_profiles(open_id,is_admin,is_reviewer) VALUES ($1,true,false),($2,false,true)`,
		"ou_"+admin, "ou_"+reviewer)
	id := uuid.NewString()
	exec(`INSERT INTO managed_agents(id,slug,owner_user_id,draft,status,published_version,is_live,running)
		VALUES ($1,'parts',$2,'{}','published',1,true,false),
		       (gen_random_uuid(),'stock',$3,'{}','published',1,true,true)`, id, owner, reviewer)

	in := agentbot.IssueRequest{Channel: "feishu", BotID: "cli_fixture", Name: "备件助手"}
	_, err := bots.Issue(ctx, reviewer, "parts", in)
	expect(err, agentbot.ErrForbidden)
	_, err = bots.List(ctx, reviewer, "parts")
	expect(err, agentbot.ErrForbidden)
	_, err = bots.List(registry.WithCredentialID(ctx, uuid.NewString()), admin, "parts")
	expect(err, agentbot.ErrForbidden)

	// Multiple submissions with the same binding or the same old ID must
	// produce exactly one usable credential and one audit entry.
	race := func(run func() (agentbot.Issued, error), loser error) agentbot.Issued {
		t.Helper()
		type result struct {
			out agentbot.Issued
			err error
		}
		start := make(chan struct{})
		done := make(chan result, 4)
		for range cap(done) {
			go func() {
				<-start
				out, err := run()
				done <- result{out, err}
			}()
		}
		close(start)
		var winner agentbot.Issued
		for range cap(done) {
			r := <-done
			if r.err != nil {
				expect(r.err, loser)
				if r.out.Token != "" {
					t.Fatal("failed mutation returned a token")
				}
			} else {
				if winner.Token != "" || r.out.Token == "" {
					t.Fatal("expected exactly one token")
				}
				winner = r.out
			}
		}
		if winner.Token == "" {
			t.Fatal("no successful mutation")
		}
		return winner
	}
	first := race(func() (agentbot.Issued, error) {
		return bots.Issue(ctx, owner, "parts", in)
	}, agentbot.ErrConflict)
	oldID := first.Binding.ID
	_, err = bots.Authenticate(ctx, "parts", first.Token)
	expect(err, agentbot.ErrOffline)
	exec(`UPDATE managed_agents SET running=true WHERE id=$1`, id)
	before, err := bots.Authenticate(ctx, "parts", first.Token)
	expect(err, nil)
	if before.AgentID != id || before.CredentialID != oldID || before.Version != 1 || before.BotID != in.BotID || before.Channel != in.Channel {
		t.Fatal("wrong authenticated principal")
	}
	_, err = bots.Authenticate(ctx, "stock", first.Token)
	expect(err, agentbot.ErrUnauthenticated)
	_, err = bots.Rotate(ctx, reviewer, "parts", oldID)
	expect(err, agentbot.ErrForbidden)
	expect(bots.Revoke(ctx, reviewer, "parts", oldID), agentbot.ErrForbidden)
	expect(bots.Revoke(ctx, admin, "stock", oldID), agentbot.ErrNotFound)
	rotated := race(func() (agentbot.Issued, error) {
		return bots.Rotate(ctx, admin, "parts", oldID)
	}, agentbot.ErrNotFound)
	expect(bots.Revoke(ctx, owner, "parts", oldID), agentbot.ErrNotFound)
	expect(bots.Current(ctx, before), agentbot.ErrUnauthenticated)
	_, err = bots.Authenticate(ctx, "parts", first.Token)
	expect(err, agentbot.ErrUnauthenticated)
	active, err := bots.Authenticate(ctx, "parts", rotated.Token)
	expect(err, nil)
	list, err := bots.List(ctx, admin, "parts")
	expect(err, nil)
	if len(list) != 1 || list[0].LastUsedAt == nil || list[0].ID != rotated.Binding.ID {
		t.Fatal("expected one current binding with usage metadata")
	}
	var digest []byte
	var validTTL bool
	expect(pool.QueryRow(ctx, `SELECT token_hash, expires_at-created_at=interval '2160 hours'
		FROM agent_bot_credentials WHERE id=$1`, active.CredentialID).Scan(&digest, &validTTL), nil)
	hash := sha256.Sum256([]byte(rotated.Token))
	if !validTTL || !bytes.Equal(digest, hash[:]) {
		t.Fatal("wrong credential lifetime or digest")
	}

	exec(`UPDATE managed_agents SET published_version=2 WHERE id=$1`, id)
	expect(bots.Current(ctx, active), agentbot.ErrConflict)
	active, err = bots.Authenticate(ctx, "parts", rotated.Token)
	expect(err, nil)
	// A failed audit must also roll back revocation.
	exec(`ALTER TABLE audit_log ADD CONSTRAINT reject_revoke CHECK(action <> 'agent.credential.revoke')`)
	if err = bots.Revoke(ctx, owner, "parts", active.CredentialID); err == nil {
		t.Fatal("unaudited revocation committed")
	}
	expect(bots.Current(ctx, active), nil)
	exec(`ALTER TABLE audit_log DROP CONSTRAINT reject_revoke`)
	exec(`UPDATE agent_bot_credentials SET created_at=created_at-interval '91 days', expires_at=expires_at-interval '91 days'
		WHERE id=$1`, active.CredentialID)
	_, err = bots.Authenticate(ctx, "parts", rotated.Token)
	expect(err, agentbot.ErrUnauthenticated)
	expect(bots.Current(ctx, active), agentbot.ErrUnauthenticated)
	fresh, err := bots.Issue(ctx, owner, "parts", in)
	expect(err, nil)
	p, err := bots.Authenticate(ctx, "parts", fresh.Token)
	expect(err, nil)
	exec(`UPDATE managed_agents SET is_live=false,running=false WHERE id=$1`, id)
	expect(bots.Current(ctx, p), agentbot.ErrOffline)
	_, err = bots.Rotate(ctx, owner, "parts", p.CredentialID)
	expect(err, agentbot.ErrOffline)
	expect(bots.Revoke(ctx, admin, "parts", p.CredentialID), nil)
	expect(bots.Current(ctx, p), agentbot.ErrUnauthenticated)

	var total, matches int
	expect(pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE
		target_type='agent' AND target_id=$1 AND request_id='bot-grant-test' AND
		detail->>'channel'='feishu' AND detail->>'bot_id'='cli_fixture' AND
		((action='agent.credential.issue' AND actor_open_id=$2 AND detail->>'credential_id' IN ($4,$6))
		OR (action='agent.credential.rotate' AND actor_open_id=$3 AND detail->>'credential_id'=$5
			AND detail->>'previous_credential_id'=$4)
		OR (action='agent.credential.revoke' AND actor_open_id=$3 AND detail->>'credential_id'=$6))
		AND detail - ARRAY['channel','bot_id','credential_id','previous_credential_id']::text[] = '{}'::jsonb)
		FROM audit_log WHERE action LIKE 'agent.credential.%'`,
		id, "ou_"+owner, "ou_"+admin, oldID, active.CredentialID, p.CredentialID).Scan(&total, &matches), nil)
	if total != 4 || matches != total {
		t.Fatal("expected metadata-only records for two grants, one rotation and one revocation", total, matches)
	}
}
