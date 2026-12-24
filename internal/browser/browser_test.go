package browser

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

func TestResponseTracking(t *testing.T) {
	pg := &Page{responses: []string{
		"https://example.com/",
		"https://example.com/api/search?q=x",
	}}
	if got := pg.ResponseIndex(); got != 2 {
		t.Fatalf("ResponseIndex() = %d, want 2", got)
	}
	if !pg.hasResponseSince("/api/search", 1) {
		t.Fatal("expected response match from index 1")
	}
	if pg.hasResponseSince("/api/search", 2) {
		t.Fatal("did not expect response match from index 2")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pg.WaitForResponse(ctx, "/api/search", 1); err != nil {
		t.Fatalf("WaitForResponse returned %v", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if err := pg.WaitForResponse(ctx2, "/missing", 0); err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestMainDocumentHeadersSameAndCrossOrigin(t *testing.T) {
	pg := &Page{
		headers:    map[string]string{"Authorization": "Bearer secret", "Referer": "https://example.com/"},
		mainOrigin: "https://example.com",
	}
	entries := pg.mainDocumentHeaders(&proto.NetworkRequest{
		URL:     "https://example.com/page",
		Headers: proto.NetworkHeaders{},
	})
	got := map[string]string{}
	for _, e := range entries {
		got[e.Name] = e.Value
	}
	if got["Authorization"] != "Bearer secret" || got["Referer"] != "https://example.com/" {
		t.Fatalf("same-origin headers = %+v", got)
	}

	entries = pg.mainDocumentHeaders(&proto.NetworkRequest{
		URL:     "https://other.example/page",
		Headers: proto.NetworkHeaders{},
	})
	got = map[string]string{}
	for _, e := range entries {
		got[e.Name] = e.Value
	}
	if _, ok := got["Authorization"]; ok {
		t.Fatalf("cross-origin Authorization leaked: %+v", got)
	}
	if got["Referer"] != "https://example.com/" {
		t.Fatalf("cross-origin Referer missing: %+v", got)
	}
}

func TestResponseTrackingIsBounded(t *testing.T) {
	pg := &Page{}
	total := maxTrackedResponses + 10
	for i := 0; i < total; i++ {
		pg.recordResponseLocked(fmt.Sprintf("https://example.com/%d", i))
	}
	if got := pg.ResponseIndex(); got != total {
		t.Fatalf("ResponseIndex() = %d, want %d", got, total)
	}
	if len(pg.responses) != maxTrackedResponses {
		t.Fatalf("tracked responses = %d, want %d", len(pg.responses), maxTrackedResponses)
	}
	if pg.hasResponseSince("example.com/0", 0) {
		t.Fatal("old response should have been evicted")
	}
	last := fmt.Sprintf("example.com/%d", total-1)
	if !pg.hasResponseSince(last, 0) || !pg.hasResponseSince(last, total-1) {
		t.Fatal("latest response should be matched")
	}
	if pg.hasResponseSince(last, total) {
		t.Fatal("did not expect response match from the future index")
	}
}

func TestWatchLoopReportsAfterConsecutiveFailures(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	err := watchLoop(ctx, 5*time.Millisecond, 5*time.Millisecond, 2, func(context.Context) error {
		calls++
		return errors.New("down")
	})
	if err == nil || calls < 2 {
		t.Fatalf("watchLoop err = %v, calls = %d", err, calls)
	}
}

func TestWatchLoopDoesNotFailOnRecovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	errCh := make(chan error, 1)
	go func() {
		errCh <- watchLoop(ctx, 2*time.Millisecond, 2*time.Millisecond, 2, func(context.Context) error {
			calls++
			if calls == 1 {
				return errors.New("transient")
			}
			return nil
		})
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("watchLoop returned %v after recovery", err)
	}
}

func TestPageCloseIsIdempotentWithoutCDP(t *testing.T) {
	pg := &Page{done: make(chan struct{})}
	if err := pg.Close(); err != nil {
		t.Fatal(err)
	}
	if err := pg.Close(); err != nil {
		t.Fatal(err)
	}
}
