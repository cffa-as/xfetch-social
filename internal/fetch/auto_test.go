package fetch

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestLooksLikeJSShell(t *testing.T) {
	shell := `<html><body><div id="root"></div><script src="/app.js"></script></body></html>`
	if !looksLikeJSShell(shell) {
		t.Fatal("expected shell page")
	}
	content := `<html><body><h1>Example Domain</h1><p>This is enough visible text to be considered real page content for auto mode decisions. ` + strings.Repeat(`Extra content. `, 10) + `</p></body></html>`
	if looksLikeJSShell(content) {
		t.Fatal("expected content page not to be a shell")
	}
	if hasHTMLMarkup(`{"ok":true}`) {
		t.Fatal("json should not be treated as html")
	}
}

func TestShouldFallbackToBrowser(t *testing.T) {
	ctx := context.Background()
	if !shouldFallbackToBrowser(ctx, &ScrapeResponse{shellLike: true}, nil) {
		t.Fatal("shell response should fallback")
	}
	if shouldFallbackToBrowser(ctx, &ScrapeResponse{}, nil) {
		t.Fatal("normal response should not fallback")
	}
	if !shouldFallbackToBrowser(ctx, nil, &APIError{Code: "blocked"}) {
		t.Fatal("blocked response should fallback")
	}
	if !shouldFallbackToBrowser(ctx, nil, &APIError{Code: "retryable", TargetStatus: 0}) {
		t.Fatal("transport error should fallback")
	}
	if shouldFallbackToBrowser(ctx, nil, &APIError{Code: "retryable", TargetStatus: 503}) {
		t.Fatal("target 5xx should not fallback")
	}
	if shouldFallbackToBrowser(ctx, nil, &APIError{Code: "not_found"}) {
		t.Fatal("not found should not fallback")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if shouldFallbackToBrowser(canceled, nil, &APIError{Code: "blocked"}) {
		t.Fatal("expired context should not fallback")
	}
}

func TestScrapeAutoUsesHTTPWhenUsable(t *testing.T) {
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return response(200, `<html><body><h1>Hello</h1><p>`+strings.Repeat("content ", 30)+`</p></body></html>`, map[string]string{"Content-Type": "text/html"}), nil
	})
	got, apiErr := svc.Scrape(context.Background(), Request{URL: "https://example.com", Format: "html"})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	resp := got.(*ScrapeResponse)
	if !resp.Success || resp.UsedMode != fetchModeHTTP || resp.Warnings != nil {
		t.Fatalf("unexpected auto response: %+v", resp)
	}
}

func TestScrapeAutoHTTPTransportErrorFallsBackOnlyIfAllowed(t *testing.T) {
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	})
	// No browser is configured, so Scrape must not proceed to browser when context is expired.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, apiErr := svc.Scrape(ctx, Request{URL: "https://example.com", Format: "html"})
	if apiErr == nil {
		t.Fatal("expected error with canceled context")
	}
}

func TestAutoErrorReportsUsedMode(t *testing.T) {
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return response(429, "rate limited", map[string]string{"Retry-After": "3"}), nil
	})
	_, apiErr := svc.Scrape(context.Background(), Request{URL: "https://example.com", Format: "html"})
	if apiErr == nil {
		t.Fatal("expected error")
	}
	if apiErr.UsedMode != fetchModeHTTP {
		t.Fatalf("used_mode = %q, want http", apiErr.UsedMode)
	}
}
