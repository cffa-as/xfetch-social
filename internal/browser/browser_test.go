package browser

import (
	"context"
	"testing"
	"time"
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
