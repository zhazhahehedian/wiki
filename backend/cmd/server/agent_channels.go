package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	"github.com/zenith-wang/it-wiki/backend/internal/feishubot"
	httpx "github.com/zenith-wang/it-wiki/backend/internal/http"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

// Managed apps have independent credentials and queues, even when platform
// login, governance notifications and knowledge ingestion are disabled.
func startAgentChannels(pool *pgxpool.Pool, protector ports.TokenProtector, handler *httpx.ManagedAgentHandler) (func(), error) {
	var rc *river.Client[pgx.Tx]
	store := repo.NewFeishuBots(pool, protector, func(ctx context.Context, tx pgx.Tx, j feishubot.Job) error {
		_, err := rc.InsertTx(ctx, tx, j, nil)
		return err
	})
	service := &feishubot.Service{Store: store, Gateway: feishubot.NewTransport()}
	handler.WithFeishu(service)
	workers := river.NewWorkers()
	river.AddWorker(workers, &feishubot.Worker{Service: service})
	var err error
	rc, err = river.NewClient(riverpgxv5.New(pool), &river.Config{
		Workers: workers, Queues: map[string]river.QueueConfig{feishubot.Queue: {MaxWorkers: 8}},
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := rc.Start(ctx); err != nil {
		cancel()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Run(ctx)
	}()
	return func() {
		cancel()
		shutdown, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_ = rc.Stop(shutdown)
		<-done
	}, nil
}
