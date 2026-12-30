package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	fb "github.com/zenith-wang/it-wiki/backend/internal/feishubot"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type FeishuBots struct {
	pool      *pgxpool.Pool
	protector ports.TokenProtector
	enqueue   func(context.Context, pgx.Tx, fb.Job) error
}

func NewFeishuBots(p *pgxpool.Pool, protector ports.TokenProtector, enqueue func(context.Context, pgx.Tx, fb.Job) error) *FeishuBots {
	return &FeishuBots{p, protector, enqueue}
}

func feishuManager(ctx context.Context, q *generated.Queries, user, slug string) (string, uuid.UUID, error) {
	who, err := identity(ctx, q, user)
	if err != nil {
		return "", uuid.Nil, err
	}
	if !who.IsAdmin || registry.CredentialID(ctx) != "" {
		return "", uuid.Nil, agent.ErrForbidden
	}
	a, err := q.AgentBotOwner(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", uuid.Nil, agent.ErrNotFound
	}
	return who.OpenID, a.ID, err
}

func (r *FeishuBots) List(ctx context.Context, user, slug string) ([]fb.Settings, error) {
	q := generated.New(r.pool)
	_, aid, err := feishuManager(ctx, q, user, slug)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListManagedFeishu(ctx, aid)
	if err != nil {
		return nil, err
	}
	out := make([]fb.Settings, 0, len(rows))
	for _, b := range rows {
		out = append(out, fb.Settings{ID: b.ID.String(), AppID: b.AppID, Enabled: b.Enabled, AllowGroups: b.AllowGroups, Revision: b.Revision, Status: b.Status, UpdatedAt: b.UpdatedAt})
	}
	return out, nil
}

type feishuSecret struct{ ID, AgentID, AppID, OpenID, Secret string }

func (r *FeishuBots) Save(ctx context.Context, user, slug string, b fb.Binding, remove bool) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	if err = lockGovernanceRole(ctx, q, user); err != nil {
		return err
	}
	actor, aid, err := feishuManager(ctx, q, user, slug)
	if err != nil {
		return err
	}
	var cipher []byte
	if b.Secret != "" {
		raw, _ := json.Marshal(feishuSecret{b.ID, aid.String(), b.AppID, b.OpenID, b.Secret})
		cipher, err = r.protector.Encrypt(string(raw))
		if err != nil {
			return err
		}
	}
	action := "create"
	id := ku(b.ID)
	switch {
	case remove:
		action = "delete"
		n, e := q.DeleteManagedFeishu(ctx, generated.DeleteManagedFeishuParams{ID: id, AgentID: aid, Revision: b.Revision})
		if e != nil {
			return e
		}
		if n == 0 {
			return fb.ErrConflict
		}
	case b.Revision > 0:
		action = "update"
		old, e := q.GetManagedFeishu(ctx, generated.GetManagedFeishuParams{ID: id, AgentID: aid})
		if errors.Is(e, pgx.ErrNoRows) {
			return fb.ErrConflict
		}
		if e != nil {
			return e
		}
		if old.AppID != b.AppID || old.Revision != b.Revision {
			return fb.ErrConflict
		}
		if cipher == nil {
			cipher, b.OpenID = old.SecretCiphertext, old.BotOpenID
		}
		n, e := q.UpdateManagedFeishu(ctx, generated.UpdateManagedFeishuParams{ID: id, AgentID: aid, Revision: b.Revision, Enabled: b.Enabled, AllowGroups: b.AllowGroups, SecretCiphertext: cipher, BotOpenID: b.OpenID})
		if e != nil {
			return e
		}
		if n == 0 {
			return fb.ErrConflict
		}
	default:
		_, err = q.CreateManagedFeishu(ctx, generated.CreateManagedFeishuParams{ID: id, AgentID: aid, AppID: b.AppID, SecretCiphertext: cipher, BotOpenID: b.OpenID, Enabled: b.Enabled, AllowGroups: b.AllowGroups})
		if errors.Is(err, pgx.ErrNoRows) {
			return fb.ErrConflict
		}
		if err != nil {
			return err
		}
	}
	err = writeAudit(ctx, q, actor, "agent.feishu."+action, "agent", aid.String(), map[string]any{
		"binding_id": b.ID, "app_id": b.AppID, "enabled": b.Enabled && !remove, "allow_groups": b.AllowGroups, "secret_changed": b.Secret != "",
	})
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *FeishuBots) binding(row generated.AgentFeishuBot) (fb.Binding, error) {
	var value feishuSecret
	plain, err := r.protector.Decrypt(row.SecretCiphertext)
	if err != nil || json.Unmarshal([]byte(plain), &value) != nil || value.ID != row.ID.String() || value.AppID != row.AppID || value.AgentID != row.AgentID.String() || value.OpenID != row.BotOpenID || value.Secret == "" {
		return fb.Binding{}, fb.ErrInvalid
	}
	return fb.Binding{Settings: fb.Settings{ID: value.ID, AppID: value.AppID, Enabled: row.Enabled, AllowGroups: row.AllowGroups, Revision: row.Revision}, AgentID: value.AgentID, OpenID: value.OpenID, Secret: value.Secret}, nil
}
func (r *FeishuBots) Claim(ctx context.Context, owner string) ([]fb.Binding, error) {
	q := generated.New(r.pool)
	rows, err := q.LeaseManagedFeishu(ctx, owner)
	if err != nil {
		return nil, err
	}
	var out []fb.Binding
	for _, row := range rows {
		b, err := r.binding(row)
		if err != nil {
			if row.Status != "error" {
				slog.WarnContext(ctx, "cannot unlock Feishu binding", "binding_id", row.ID)
			}
			_ = q.StatusManagedFeishu(ctx, generated.StatusManagedFeishuParams{ID: row.ID, Revision: row.Revision, LeaseOwner: owner, Status: "error"})
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

func (r *FeishuBots) Release(ctx context.Context, owner string) error {
	return generated.New(r.pool).ReleaseManagedFeishu(ctx, owner)
}
func (r *FeishuBots) Status(ctx context.Context, owner string, b fb.Binding, status string) error {
	return generated.New(r.pool).StatusManagedFeishu(ctx, generated.StatusManagedFeishuParams{ID: ku(b.ID), Revision: b.Revision, LeaseOwner: owner, Status: status})
}

func eventDigest(parts ...string) string {
	raw, _ := json.Marshal(parts)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

type encryptedEvent struct {
	Binding  string
	Revision int64
	Message  fb.Message
}

func (r *FeishuBots) Accept(ctx context.Context, owner string, b fb.Binding, m fb.Message) error {
	raw, _ := json.Marshal(encryptedEvent{b.ID, b.Revision, m})
	cipher, err := r.protector.Encrypt(string(raw))
	if err != nil {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	scope := eventDigest(b.ID, m.ChatID, m.SenderID)
	if err = q.LockFeishuScope(ctx, scope); err != nil {
		return err
	}
	id, err := q.EnqueueManagedFeishu(ctx, generated.EnqueueManagedFeishuParams{
		MessageHash: eventDigest(b.AppID, m.MessageID), ScopeHash: scope, Ciphertext: cipher, BotID: ku(b.ID), BotRevision: b.Revision,
		LeaseOwner: owner, IsGroup: m.ChatType == "group",
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = r.enqueue(ctx, tx, fb.Job{ID: id}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *FeishuBots) Load(ctx context.Context, id int64) (fb.Delivery, error) {
	var d fb.Delivery
	row, err := generated.New(r.pool).LoadManagedFeishuJob(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, fb.ErrStale
	}
	if err != nil {
		return d, err
	}
	if row.QueueBusy {
		return d, fb.ErrQueued
	}
	b, err := r.binding(row.AgentFeishuBot)
	if err != nil {
		return d, err
	}
	i := row.AgentFeishuInbox
	plain, err := r.protector.Decrypt(i.Ciphertext)
	var e encryptedEvent
	if err != nil || json.Unmarshal([]byte(plain), &e) != nil || e.Binding != b.ID || e.Revision != b.Revision ||
		eventDigest(b.AppID, e.Message.MessageID) != i.MessageHash || eventDigest(b.ID, e.Message.ChatID, e.Message.SenderID) != i.ScopeHash ||
		(e.Message.ChatType == "group" && !b.AllowGroups) {
		return d, fb.ErrStale
	}
	return fb.Delivery{Binding: b, Version: int(i.Version), Scope: i.ScopeHash, Message: e.Message}, nil
}
func (r *FeishuBots) Current(ctx context.Context, d fb.Delivery) error {
	ok, err := generated.New(r.pool).CheckManagedFeishuJob(ctx, generated.CheckManagedFeishuJobParams{ID: ku(d.ID), Revision: d.Revision, PublishedVersion: int32(d.Version)})
	if err != nil {
		return err
	}
	if !ok {
		return fb.ErrStale
	}
	return nil
}
func (r *FeishuBots) Finish(ctx context.Context, id int64, status string) error {
	return generated.New(r.pool).FinishManagedFeishuJob(ctx, generated.FinishManagedFeishuJobParams{ID: id, Outcome: status})
}
func (r *FeishuBots) Purge(ctx context.Context) error {
	q := generated.New(r.pool)
	return errors.Join(q.ExpireManagedFeishuJobs(ctx), q.PurgeManagedFeishuJobs(ctx), q.PurgeExpiredAgentMemory(ctx))
}
