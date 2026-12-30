package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/zenith-wang/it-wiki/backend/internal/mcphost"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func startMCPHost(pool *pgxpool.Pool, bundles mcphost.Bundles) (*mcphost.Service, func(), error) {
	s := &mcphost.Service{Store: repo.NewMCPRuntimes(pool), Bundles: bundles}
	url, token, caPath := os.Getenv("MCP_RUNNER_URL"), os.Getenv("MCP_RUNNER_TOKEN"), os.Getenv("MCP_RUNNER_CA_FILE")
	if url == "" && token == "" && caPath == "" {
		return s, func() {}, nil
	}
	var ca []byte
	var err error
	if caPath != "" {
		if ca, err = os.ReadFile(caPath); err != nil || len(ca) == 0 {
			return nil, nil, errors.New("invalid MCP_RUNNER_CA_FILE")
		}
	}
	node, err := mcpnode.NewClient(url, token, ca)
	if err != nil {
		return nil, nil, err
	}
	s.Node = node
	workers := river.NewWorkers()
	river.AddWorker(workers, &mcphost.Worker{Service: s})
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{mcphost.Queue: {MaxWorkers: 2}}})
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err = client.Start(ctx); err != nil {
		cancel()
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Dispatch(ctx, func(c context.Context, j mcphost.Job) error { _, e := client.Insert(c, j, nil); return e })
	}()
	return s, func() {
		cancel()
		<-done
		stop, end := context.WithTimeout(context.Background(), 15*time.Second)
		defer end()
		_ = client.Stop(stop)
	}, nil
}
