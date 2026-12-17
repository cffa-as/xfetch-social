package browser

import (
	"context"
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
