package feishubot

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Each replica only connects the applications for which it holds a database
// lease. Revocation also fences incoming events and pending replies in SQL.
func (s *Service) Run(ctx context.Context) {
	owner := uuid.NewString()
	type listener struct {
		revision int64
		stop     context.CancelFunc
	}
	live := map[string]listener{}
	var wg sync.WaitGroup
	defer func() {
		for _, item := range live {
			item.stop()
		}
		wg.Wait()
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.Store.Release(cleanup, owner)
	}()
	syncBots := func() {
		fetch, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		bindings, err := s.Store.Claim(fetch, owner)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("unable to refresh managed Feishu connections")
			}
			bindings = nil
		}
		active := map[string]bool{}
		for _, bot := range bindings {
			active[bot.ID] = true
			if old, ok := live[bot.ID]; ok {
				if old.revision == bot.Revision {
					continue
				}
				old.stop()
			}
			child, stop := context.WithCancel(ctx)
			live[bot.ID] = listener{revision: bot.Revision, stop: stop}
			wg.Add(1)
			go func() { defer wg.Done(); s.maintain(child, owner, bot) }()
		}
		for id, item := range live {
			if !active[id] {
				item.stop()
				delete(live, id)
			}
		}
	}
	syncBots()
	refresh := time.NewTicker(4 * time.Second)
	purge := time.NewTicker(time.Minute)
	defer refresh.Stop()
	defer purge.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-refresh.C:
			syncBots()
		case <-purge.C:
			cleanup, cancel := context.WithTimeout(ctx, 5*time.Second)
			if s.Store.Purge(cleanup) != nil && ctx.Err() == nil {
				slog.Warn("agent retention cleanup failed")
			}
			cancel()
		}
	}
}

func (s *Service) maintain(ctx context.Context, owner string, b Binding) {
	status := func(value string) {
		op, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_ = s.Store.Status(op, owner, b, value)
	}
	accept := func(c context.Context, m Message) error {
		if m.ChatType == "group" && !b.AllowGroups {
			return nil
		}
		if m.ChatType != "group" && m.ChatType != "p2p" || m.SenderID == "" || m.MessageID == "" || m.ChatID == "" {
			return nil
		}
		return s.Store.Accept(c, owner, b, m)
	}
	delay := time.Second
	for ctx.Err() == nil {
		status("connecting")
		_ = s.Gateway.Listen(ctx, b.AppID, b.Secret, b.OpenID, func() { status("connected"); delay = time.Second }, accept)
		if ctx.Err() != nil {
			return
		}
		status("error")
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(60*time.Second, delay*2)
	}
}
