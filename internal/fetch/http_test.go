package fetch

import (
	"context"
	"encoding/json"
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

func TestFetchHTTPModeRawAndJSON(t *testing.T) {
	payload := `{"code":0,"data":{"note":"<p>hi</p>"}}`
	svc := newHTTPTestService(func(r *http.Request) (*http.Response, error) {
		return response(200, payload, map[string]string{
			"Content-Type": "application/json; charset=utf-8",
		}), nil
	})
	got, apiErr := svc.Scrape(context.Background(), Request{
		URL:       "https://api.example.com/item?id=1",
		Format:    formatRaw,
		FetchMode: fetchModeAuto,
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	resp := got.(*ScrapeResponse)
	if !resp.Success || resp.UsedMode != fetchModeHTTP || resp.Warnings != nil {
		t.Fatalf("unexpected auto raw json response: %+v", resp)
	}
	if resp.Body == nil || *resp.Body != payload || resp.HTML != nil || resp.Markdown != nil {
		t.Fatalf("unexpected formatted fields: %+v", resp)
	}

	rawJSON, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), `"body":`) {
		t.Fatalf("expected body in raw json, got %s", rawJSON)
	}

	// Ensure legacy html mode omits "body" for backward compatibility.
	htmlResp := &ScrapeResponse{Success: true, Status: 200, HTML: strPtr("<p>ok</p>")}
	htmlJSON, err := json.Marshal(htmlResp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(htmlJSON), `"body"`) {
		t.Fatalf("expected body to be omitted in html mode, got %s", htmlJSON)
	}
}
