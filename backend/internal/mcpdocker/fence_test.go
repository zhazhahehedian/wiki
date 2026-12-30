package mcpdocker

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestDurableFenceRejectsStaleOperations(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	check := func(revision int64, action string, want error) {
		t.Helper()
		if err := e.Fence(ctx, testID, revision, action); err != want {
			t.Fatalf("revision %d action %s: got %v, want %v", revision, action, err, want)
		}
	}
	check(0, "deploy", ErrInvalid)
	check(1, "unknown", ErrInvalid)
	check(1, "deploy", nil)
	check(1, "deploy", nil)
	check(1, "stop", nil) // failed discovery at the same revision
	check(1, "deploy", ErrStale)
	check(1, "start", ErrStale)
	check(2, "call", ErrStale)
	check(2, "status", nil)
	check(3, "start", nil)
	check(4, "call", nil)
	check(5, "remove", nil)
	if err := e.Remove(ctx, testID); err != nil {
		t.Fatal(err)
	}
	var err error
	e, err = New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	check(4, "deploy", ErrStale)
	check(5, "stop", ErrStale)
	check(5, "remove", nil)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err = e.Fence(cancelled, testID, 99, "remove"); err != context.Canceled {
		t.Fatal("cancelled fence", err)
	}
	check(5, "remove", nil)
	if err = os.WriteFile(filepath.Join(e.cfg.Root, ".revision-"+testID), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check(6, "deploy", ErrConflict)
}

func TestConcurrentFencesKeepHighestRevision(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			revision := int64(i + 1)
			if err := e.Fence(ctx, testID, revision, "start"); err != nil && err != ErrStale {
				t.Errorf("revision %d: %v", revision, err)
			}
		}()
	}
	wg.Wait()
	if err := e.Fence(ctx, testID, 19, "remove"); err != ErrStale {
		t.Fatal("concurrent management rolled back latest revision", err)
	}
}
