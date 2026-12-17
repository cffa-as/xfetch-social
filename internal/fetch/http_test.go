package fetch

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cffa-as/xfetch-social/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newHTTPTestService(rt roundTripFunc) *Service {
	return &Service{
		cfg:        config.Config{UserAgent: "xfetch-test-agent"},
		httpClient: &http.Client{Transport: rt},
	}
}

func response(status int, body string, headers map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestFetchHTTPModeSuccess(t *testing.T) {
	var gotCookie, gotUA, gotConditional, gotAuth string
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		gotCookie = r.Header.Get("Cookie")
		gotUA = r.Header.Get("User-Agent")
		gotConditional = r.Header.Get("If-None-Match")
		gotAuth = r.Header.Get("Authorization")
		return response(200, "<html><body><h1>Hello</h1></body></html>", map[string]string{
			"Content-Type": "text/html; charset=utf-8",
			"ETag":         `"v1"`,
		}), nil
	})
	got, apiErr := svc.fetchHTTP(context.Background(), Request{
		URL:     "https://example.com/page",
		Format:  "html",
		Cookie:  "a=1; b=2",
		Headers: map[string]string{"If-None-Match": `"v1"`, "Authorization": "Bearer target-token"},
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	resp := got.(*ScrapeResponse)
	if !resp.Success || resp.Status != 200 || resp.HTML == nil || *resp.HTML == "" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Headers["etag"] != `"v1"` || resp.Headers["content_type"] != "text/html; charset=utf-8" {
		t.Fatalf("unexpected headers: %+v", resp.Headers)
	}
	if gotCookie != "a=1; b=2" || gotUA != "xfetch-test-agent" || gotConditional != `"v1"` || gotAuth != "Bearer target-token" {
		t.Fatalf("request headers not forwarded: cookie=%q ua=%q cond=%q auth=%q", gotCookie, gotUA, gotConditional, gotAuth)
	}
}

func TestFetchHTTPModeMarkdownAndNotModified(t *testing.T) {
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return response(200, "<html><body><h1>Hello</h1></body></html>", nil), nil
	})
	got, apiErr := svc.fetchHTTP(context.Background(), Request{URL: "https://example.com", Format: "markdown"})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	resp := got.(*ScrapeResponse)
	if resp.Markdown == nil || !strings.Contains(*resp.Markdown, "Hello") {
		t.Fatalf("unexpected markdown: %+v", resp)
	}

	svc = newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return response(304, "", map[string]string{"ETag": `"v1"`}), nil
	})
	got, apiErr = svc.fetchHTTP(context.Background(), Request{URL: "https://example.com", Format: "html"})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	resp = got.(*ScrapeResponse)
	if !resp.NotModified || resp.Status != 304 || resp.HTML != nil {
		t.Fatalf("unexpected 304 response: %+v", resp)
	}
}

func TestFetchHTTPModeBlocksRedirectToPrivate(t *testing.T) {
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Location", "http://127.0.0.1/secret")
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	_, apiErr := svc.fetchHTTP(context.Background(), Request{URL: "https://example.com", Format: "html"})
	if apiErr == nil || apiErr.Code != "bad_params" {
		t.Fatalf("expected bad_params for private redirect, got %+v", apiErr)
	}
}

func TestFetchHTTPModeRejectsOversizedBody(t *testing.T) {
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return response(200, strings.Repeat("a", maxHTTPResponseBytes+1), nil), nil
	})
	_, apiErr := svc.fetchHTTP(context.Background(), Request{URL: "https://example.com", Format: "html"})
	if apiErr == nil || apiErr.Code != "too_large" || apiErr.HTTPStatus != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected too_large, got %+v", apiErr)
	}
}
