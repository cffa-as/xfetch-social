package fetch

import (
	"context"
	"strings"
	"testing"

	"github.com/cffa-as/xfetch-social/internal/action"
)

func strPtr(s string) *string { return &s }
func intPtr(n int) *int       { return &n }

func TestValidateRequest(t *testing.T) {
	base := func() Request { return Request{URL: "https://example.com/page"} }

	t.Run("defaults", func(t *testing.T) {
		r := base()
		if apiErr := r.Validate(context.Background()); apiErr != nil {
			t.Fatal(apiErr)
		}
		if r.Format != "markdown" || r.timeoutMs() != 60000 || r.FetchMode != fetchModeAuto {
			t.Fatalf("unexpected defaults: %+v", r)
		}
	})

	bad := []struct {
		name string
		req  Request
	}{
		{"missing url and session", Request{}},
		{"mixed url and session", Request{URL: "https://example.com", SessionID: "sess_x"}},
		{"close without session", Request{URL: "https://example.com", CloseSession: true}},
		{"close with actions", Request{SessionID: "sess_x", CloseSession: true, Actions: []action.Action{{Type: "press", Key: strPtr("Enter")}}}},
		{"close with keep", Request{SessionID: "sess_x", CloseSession: true, KeepSession: true}},
		{"bad scheme", Request{URL: "ftp://example.com"}},
		{"loopback", Request{URL: "http://127.0.0.1/"}},
		{"localhost", Request{URL: "http://localhost/"}},
		{"private", Request{URL: "http://10.0.0.1/"}},
		{"metadata", Request{URL: "http://169.254.169.254/latest"}},
		{"bad header cookie", Request{URL: "https://example.com", Headers: map[string]string{"Cookie": "a=1"}}},
		{"bad header host", Request{URL: "https://example.com", Headers: map[string]string{"Host": "evil.com"}}},
		{"bad header forwarded", Request{URL: "https://example.com", Headers: map[string]string{"X-Forwarded-For": "1.2.3.4"}}},
		{"bad header name", Request{URL: "https://example.com", Headers: map[string]string{"Bad Name": "x"}}},
		{"bad header value", Request{URL: "https://example.com", Headers: map[string]string{"X-Test": "a\r\nb"}}},
		{"bad format", Request{URL: "https://example.com", Format: "text"}},
		{"timeout too small", Request{URL: "https://example.com", TimeoutMs: intPtr(999)}},
		{"timeout too large", Request{URL: "https://example.com", TimeoutMs: intPtr(300001)}},
		{"wait_ms negative", Request{URL: "https://example.com", WaitMs: -1}},
		{"wait_ms too large", Request{URL: "https://example.com", WaitMs: 30001}},
		{"bad mode", Request{URL: "https://example.com", FetchMode: "js"}},
		{"http mode with wait_ms", Request{URL: "https://example.com", FetchMode: fetchModeHTTP, WaitMs: 1000}},
		{"http mode with actions", Request{URL: "https://example.com", FetchMode: fetchModeHTTP, Actions: []action.Action{{Type: "press", Key: strPtr("Enter")}}}},
		{"http mode with keep_session", Request{URL: "https://example.com", FetchMode: fetchModeHTTP, KeepSession: true}},
		{"http mode with session", Request{SessionID: "sess_x", FetchMode: fetchModeHTTP}},
		{"bad action", Request{URL: "https://example.com", Actions: []action.Action{{Type: "click"}}}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if apiErr := tc.req.Validate(context.Background()); apiErr == nil || apiErr.Code != "bad_params" {
				t.Fatalf("expected bad_params, got %v", apiErr)
			}
		})
	}
}

func TestValidateAllowsConditionalHeaders(t *testing.T) {
	r := Request{
		URL:    "https://example.com/page",
		Format: "html",
		Headers: map[string]string{
			"If-None-Match":     `"v1"`,
			"if-modified-since": "Wed, 21 Oct 2015 07:28:00 GMT",
			"Authorization":     "Bearer target-token",
			"User-Agent":        "Custom UA",
			"Referer":           "https://example.com/",
		},
	}
	if apiErr := r.Validate(context.Background()); apiErr != nil {
		t.Fatal(apiErr)
	}
	if len(r.Headers) != 5 {
		t.Fatalf("headers lost: %+v", r.Headers)
	}
}

func TestMapPageError(t *testing.T) {
	if e := mapPageError(429, "https://example.com", map[string]string{"Retry-After": "12"}, "", "sess_1"); e.Code != "rate_limited" || e.RetryAfterS != 12 || !e.Retryable {
		t.Fatalf("unexpected 429 mapping: %+v", e)
	}
	if e := mapPageError(404, "https://example.com", nil, "", ""); e.Code != "not_found" || e.HTTPStatus != 404 {
		t.Fatalf("unexpected 404 mapping: %+v", e)
	}
	if e := mapPageError(503, "https://example.com", nil, "", ""); e.Code != "retryable" || e.HTTPStatus != 502 {
		t.Fatalf("unexpected 503 mapping: %+v", e)
	}
	if e := mapPageError(200, "https://passport.example.com/login", nil, "", ""); e.Code != "blocked" || e.HTTPStatus != 403 {
		t.Fatalf("unexpected blocked mapping: %+v", e)
	}
	if e := mapPageError(418, "https://example.com", nil, "", ""); e.Code != "retryable" || !strings.Contains(e.Message, "418") {
		t.Fatalf("unexpected 418 mapping: %+v", e)
	}
}

func TestSlimHeadersAndRetryAfter(t *testing.T) {
	h := map[string]string{"ETag": `"abc"`, "Last-Modified": "yesterday", "Content-Type": "text/html", "Retry-After": "7"}
	slim := slimHeaders(h)
	if slim["etag"] != `"abc"` || slim["last_modified"] != "yesterday" || slim["content_type"] != "text/html" {
		t.Fatalf("unexpected slim headers: %+v", slim)
	}
	if retryAfter(h) != 7 || retryAfter(map[string]string{"retry-after": "bad"}) != 0 {
		t.Fatal("unexpected retry-after parsing")
	}
}

func TestValidateAllowsWaitMs(t *testing.T) {
	r := Request{URL: "https://example.com/page", WaitMs: 2000}
	if apiErr := r.Validate(context.Background()); apiErr != nil {
		t.Fatal(apiErr)
	}
	if r.WaitMs != 2000 {
		t.Fatalf("wait_ms lost: %d", r.WaitMs)
	}
}

func TestContentWarning(t *testing.T) {
	if got := contentWarning(200, 89, true); got != "low_visible_content" {
		t.Fatalf("got %q", got)
	}
	if got := contentWarning(200, lowVisibleContentThreshold, true); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := contentWarning(200, 0, false); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := contentWarning(204, 0, true); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestValidateAllowsModes(t *testing.T) {
	r := Request{
		URL:       "https://example.com/page",
		Format:    "html",
		Cookie:    "a=1",
		FetchMode: fetchModeHTTP,
	}
	if apiErr := r.Validate(context.Background()); apiErr != nil {
		t.Fatal(apiErr)
	}
	if r.FetchMode != fetchModeHTTP || r.needsBrowser() {
		t.Fatalf("unexpected http request: %+v", r)
	}
	defaultReq := Request{URL: "https://example.com/page"}
	if apiErr := defaultReq.Validate(context.Background()); apiErr != nil {
		t.Fatal(apiErr)
	}
	if defaultReq.FetchMode != fetchModeAuto || defaultReq.needsBrowser() {
		t.Fatalf("unexpected default request: %+v", defaultReq)
	}
	autoBrowser := Request{URL: "https://example.com/page", FetchMode: fetchModeAuto, WaitMs: 100}
	if apiErr := autoBrowser.Validate(context.Background()); apiErr != nil {
		t.Fatal(apiErr)
	}
	if !autoBrowser.needsBrowser() {
		t.Fatal("wait_ms should force browser in auto mode")
	}
	rawReq := Request{URL: "https://api.example.com/data", Format: formatRaw, FetchMode: fetchModeHTTP}
	if apiErr := rawReq.Validate(context.Background()); apiErr != nil {
		t.Fatalf("raw format should be valid: %+v", apiErr)
	}
}
