// Package feishubot owns managed Feishu applications, independent of the
// platform's login and notification credentials.
package feishubot

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

var (
	ErrInvalid  = errors.New("invalid Feishu bot settings")
	ErrConflict = errors.New("Feishu binding changed or already in use")
	ErrVerify   = errors.New("unable to verify Feishu app")
	ErrStale    = errors.New("Feishu binding disabled or changed")
	ErrQueued   = errors.New("earlier Feishu message pending")
	appPattern  = regexp.MustCompile("^cli_[a-zA-Z0-9_-]{1,120}$")
)

type Settings struct {
	ID          string    `json:"id"`
	AppID       string    `json:"appId"`
	Enabled     bool      `json:"enabled"`
	AllowGroups bool      `json:"allowGroups"`
	Revision    int64     `json:"revision"`
	Status      string    `json:"status"`
	UpdatedAt   time.Time `json:"updatedAt"`
}
type Input struct {
	AppID       string `json:"appId"`
	Secret      string `json:"appSecret"`
	Enabled     *bool  `json:"enabled"`
	AllowGroups *bool  `json:"allowGroups"`
	Revision    int64  `json:"revision"`
}
type Binding struct {
	Settings
	AgentID string
	OpenID  string
	Secret  string `json:"-"`
}
type Delivery struct {
	Binding
	Version int
	Scope   string
	Message Message
}
type Gateway interface {
	Verify(context.Context, string, string) (string, error)
	Listen(context.Context, string, string, string, func(), func(context.Context, Message) error) error
	Reply(context.Context, string, string, string, string) error
}
type Store interface {
	List(ctx context.Context, user, slug string) ([]Settings, error)
	Save(ctx context.Context, user, slug string, bot Binding, remove bool) error
	Claim(context.Context, string) ([]Binding, error)
	Release(context.Context, string) error
	Status(ctx context.Context, owner string, b Binding, status string) error
	Accept(context.Context, string, Binding, Message) error
	Load(context.Context, int64) (Delivery, error)
	Current(context.Context, Delivery) error
	Finish(context.Context, int64, string) error
	Purge(context.Context) error
}

type Service struct {
	Store   Store
	Gateway Gateway
	Invoke  func(context.Context, Delivery, func(context.Context) error) (string, error)
}

// Authorize before calling Feishu and again in the write transaction. A
// disabled binding can be removed even if the app credentials no longer work.
func (s *Service) Save(ctx context.Context, user, slug, id string, in Input, remove bool) error {
	all, err := s.Store.List(ctx, user, slug)
	if err != nil {
		return err
	}
	b := Binding{}
	if id != "" {
		for _, row := range all {
			if row.ID == id {
				b.Settings = row
				break
			}
		}
		if b.ID == "" || b.Revision != in.Revision || in.AppID != "" {
			return ErrConflict
		}
		if remove {
			return s.Store.Save(ctx, user, slug, b, true)
		}
	} else {
		b.AppID = strings.TrimSpace(in.AppID)
		b.ID = uuid.NewString()
		if !appPattern.MatchString(b.AppID) || in.Revision != 0 || remove {
			return ErrInvalid
		}
	}
	if in.Enabled == nil || in.AllowGroups == nil {
		return ErrInvalid
	}
	b.Enabled, b.AllowGroups = *in.Enabled, *in.AllowGroups
	b.Secret = strings.TrimSpace(in.Secret)
	if b.Secret == "" && id == "" || len(b.Secret) > 1024 || strings.IndexFunc(b.Secret, unicode.IsSpace) >= 0 || strings.IndexFunc(b.Secret, unicode.IsControl) >= 0 {
		return ErrInvalid
	}
	if b.Secret != "" {
		b.OpenID, err = s.Gateway.Verify(ctx, b.AppID, b.Secret)
		if err != nil || b.OpenID == "" {
			return ErrVerify
		}
	}
	return s.Store.Save(ctx, user, slug, b, false)
}

const Queue = "agent_feishu"

type Job struct {
	ID int64 `json:"id"`
}

func (Job) Kind() string                 { return "agent_feishu_v1" }
func (Job) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: Queue, MaxAttempts: 1} }

type Worker struct {
	river.WorkerDefaults[Job]
	Service *Service
}

func (*Worker) Timeout(*river.Job[Job]) time.Duration { return 85 * time.Second }
func (w *Worker) Work(ctx context.Context, job *river.Job[Job]) error {
	s, id := w.Service, job.Args.ID
	d, err := s.Store.Load(ctx, id)
	if errors.Is(err, ErrQueued) {
		return river.JobSnooze(time.Second)
	}
	outcome := "failed"
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = s.Store.Finish(cleanup, id, outcome)
	}()
	if errors.Is(err, ErrStale) {
		outcome = "dropped"
		return nil
	}
	if err != nil {
		return errors.New("Feishu delivery unavailable")
	}
	requestID := logx.NewRequestID()
	ctx = registry.WithRequestID(logx.WithRequestID(ctx, requestID), requestID)
	guard := func(ctx context.Context) error { return s.Store.Current(ctx, d) }
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	output, runErr := s.Invoke(runCtx, d, guard)
	if err = guard(ctx); errors.Is(err, ErrStale) {
		outcome = "dropped"
		return nil
	}
	if err != nil {
		return errors.New("Feishu authorization unavailable")
	}
	if runErr != nil {
		output = "助手暂时无法完成请求，请稍后重试。请求编号 " + requestID
	}
	if err = s.Gateway.Reply(ctx, d.AppID, d.Secret, d.Message.MessageID, output); err != nil {
		return errors.New("Feishu reply failed")
	}
	if runErr == nil {
		outcome = "replied"
	} else {
		outcome = "agent_error"
	}
	return nil
}
