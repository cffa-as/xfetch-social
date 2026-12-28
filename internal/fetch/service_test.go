package fetch

import (
	"context"
	"strings"
	"testing"

	"github.com/cffa-as/xfetch-social/internal/browser"
	"github.com/cffa-as/xfetch-social/internal/config"
	"github.com/cffa-as/xfetch-social/internal/session"
)

func TestBrowserResponseTooLarge(t *testing.T) {
	if apiErr := browserResponseTooLarge(strings.Repeat("a", maxBrowserResponseBytes)); apiErr != nil {
		t.Fatalf("exact limit should be accepted, got %+v", apiErr)
	}
	apiErr := browserResponseTooLarge(strings.Repeat("a", maxBrowserResponseBytes+1))
	if apiErr == nil || apiErr.Code != "too_large" || apiErr.HTTPStatus != 413 {
		t.Fatalf("expected too_large, got %+v", apiErr)
	}
}

func TestFetchNewReleasesSlotWhenBrowserNotStarted(t *testing.T) {
	cfg := config.Default()
	cfg.Token = "x"
	cfg.MaxConcurrency = 1
	sessions := session.New(cfg)
	svc := New(cfg, browser.New(cfg), sessions)
	_, apiErr := svc.fetchNew(context.Background(), Request{URL: "https://example.com", Format: "html"})
	if apiErr == nil {
		t.Fatal("expected browser setup error")
	}
	if got := sessions.InUse(); got != 0 {
		t.Fatalf("concurrency slots in use = %d, want 0", got)
	}
}

func TestCheckHealthReportsBrowserDown(t *testing.T) {
	cfg := config.Default()
	cfg.Token = "x"
	svc := New(cfg, browser.New(cfg), session.New(cfg))
	health := svc.CheckHealth(context.Background())
	if health.OK || health.BrowserOK {
		t.Fatalf("expected unhealthy browser, got %+v", health)
	}
}

func TestSetFormattedContent(t *testing.T) {
	resp := &ScrapeResponse{}
	if apiErr := setFormattedContent(resp, formatRaw, `{"ok":true}`, ""); apiErr != nil {
		t.Fatal(apiErr)
	}
	if resp.Body == nil || *resp.Body != `{"ok":true}` || resp.HTML != nil || resp.Markdown != nil {
		t.Fatalf("unexpected raw content: %+v", resp)
	}
}
