package session

import (
	"context"
	"testing"
	"time"

	"github.com/cffa-as/xfetch-social/internal/config"
)

func testManager(maxSessions, maxConcurrency int) *Manager {
	cfg := config.Default()
	cfg.Token = "x"
	cfg.MaxSessions = maxSessions
	cfg.MaxConcurrency = maxConcurrency
	return New(cfg)
}

func TestPutEvictsOldestIdle(t *testing.T) {
	m := testManager(2, 2)
	s1 := &Session{ID: "s1", lock: make(chan struct{}, 1), lastUsed: time.Now().Add(-time.Minute)}
	s2 := &Session{ID: "s2", lock: make(chan struct{}, 1), lastUsed: time.Now().Add(-30 * time.Second)}
	s3 := &Session{ID: "s3", lock: make(chan struct{}, 1)}
	m.sessions["s1"] = s1
	m.sessions["s2"] = s2
	evicted, err := m.Put(s3)
	if err != nil {
		t.Fatal(err)
	}
	if evicted != s1 || !s1.Closed() {
		t.Fatalf("expected s1 evicted, got %+v", evicted)
	}
	if m.Count() != 2 {
		t.Fatalf("session count = %d, want 2", m.Count())
	}
}

func TestPutRejectsWhenAllActive(t *testing.T) {
	m := testManager(1, 1)
	s1 := &Session{ID: "s1", lock: make(chan struct{}, 1)}
	m.sessions["s1"] = s1
	if active := m.GetActive("s1"); active != s1 {
		t.Fatal("expected active session")
	}
	if _, err := m.Put(&Session{ID: "s2", lock: make(chan struct{}, 1)}); err != ErrTooManySessions {
		t.Fatalf("got %v, want ErrTooManySessions", err)
	}
	m.DoneActive(s1)
	if _, err := m.Put(&Session{ID: "s2", lock: make(chan struct{}, 1)}); err != nil {
		t.Fatalf("expected idle eviction after done, got %v", err)
	}
}

func TestAcquireLimitsConcurrency(t *testing.T) {
	m := testManager(1, 1)
	ctx := context.Background()
	if err := m.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := m.Acquire(waitCtx); err != context.DeadlineExceeded {
		t.Fatalf("got %v, want deadline exceeded", err)
	}
	m.Release()
	if err := m.Acquire(ctx); err != nil {
		t.Fatalf("expected slot after release, got %v", err)
	}
	m.Release()
}
