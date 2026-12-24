package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cffa-as/xfetch-social/internal/browser"
	"github.com/cffa-as/xfetch-social/internal/config"
	"github.com/cffa-as/xfetch-social/internal/fetch"
	"github.com/cffa-as/xfetch-social/internal/session"
)

func newTestHandler(t *testing.T) (*Handler, *session.Manager) {
	t.Helper()
	cfg := config.Default()
	cfg.Token = "test-token"
	cfg.MaxSessions = 2
	cfg.MaxConcurrency = 2
	sessions := session.New(cfg)
	sessions.StartCleanup()
	t.Cleanup(sessions.Stop)
	svc := fetch.New(cfg, nil, sessions)
	return NewHandler(svc, cfg.Token), sessions
}

func TestHealthz(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var body fetch.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || !body.BrowserOK || body.Sessions != 0 || body.MaxSessions != 2 {
		t.Fatalf("unexpected health body: %+v", body)
	}
}

func TestHealthzReportsBrowserDown(t *testing.T) {
	cfg := config.Default()
	cfg.Token = "test-token"
	sessions := session.New(cfg)
	sessions.StartCleanup()
	t.Cleanup(sessions.Stop)
	h := NewHandler(fetch.New(cfg, browser.New(cfg), sessions), cfg.Token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body fetch.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.OK || body.BrowserOK {
		t.Fatalf("unexpected health body: %+v", body)
	}
}

func TestScrapeRequiresAuth(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{"url":"https://example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Success || body.Error.Code != "unauthorized" || body.Error.Retryable {
		t.Fatalf("unexpected error body: %+v", body)
	}
}

func TestScrapeRejectsInvalidJSON(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{"url":"https://example.com","unknown":1}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "bad_params" {
		t.Fatalf("unexpected error body: %+v", body)
	}
}

func TestScrapeValidationRunsBeforeBrowser(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{"url":"http://127.0.0.1/"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "bad_params" {
		t.Fatalf("unexpected error body: %+v", body)
	}
}

func TestScrapeRejectsOversizedBody(t *testing.T) {
	h, _ := newTestHandler(t)
	big := `{"url":"https://example.com","cookie":"` + strings.Repeat("a", maxBodyBytes+10) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(big))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "request body too large") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func authGet(h *Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMetricsAndStatusRequireAuth(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, path := range []string{"/metrics", "/status"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatalf("%s status = %d, want 401", path, rec.Code)
		}
	}
}

func TestMetricsExposesGaugesAndCounters(t *testing.T) {
	h, _ := newTestHandler(t)

	healthReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	h.ServeHTTP(httptest.NewRecorder(), healthReq)

	req := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{"url":"http://127.0.0.1/"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	h.ServeHTTP(httptest.NewRecorder(), req)

	rec := authGet(h, "/metrics")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("content-type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"xfetch_inflight_requests 0",
		"xfetch_sessions 0",
		"xfetch_max_sessions 2",
		"xfetch_concurrency_in_use 0",
		"xfetch_max_concurrency 2",
		"xfetch_scrape_success_total 0",
		`xfetch_scrape_errors_total{code="bad_params"} 1`,
		`xfetch_http_requests_total{method="GET",path="/healthz",status="200"} 1`,
		`xfetch_http_request_duration_seconds_count{method="GET",path="/healthz"} 1`,
		`xfetch_http_request_duration_seconds_bucket{method="GET",path="/healthz",le="+Inf"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q\n%s", want, body)
		}
	}
}

func TestStatusShowsInflightTask(t *testing.T) {
	h, _ := newTestHandler(t)
	h.tasks.add(inflightTask{
		RequestID:  "req_test",
		Kind:       "session_continue",
		TargetHost: "example.com",
		SessionID:  "sess_test",
		StartedAt:  time.Now().Add(-1500 * time.Millisecond),
	})
	defer h.tasks.remove("req_test")

	rec := authGet(h, "/status")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.InflightCount != 1 || len(body.Inflight) != 1 {
		t.Fatalf("unexpected status body: %+v", body)
	}
	task := body.Inflight[0]
	if task.RequestID != "req_test" || task.Kind != "session_continue" || task.TargetHost != "example.com" || task.SessionID != "sess_test" {
		t.Fatalf("unexpected inflight task: %+v", task)
	}
	if task.ElapsedMs < 1000 {
		t.Fatalf("elapsed_ms = %d, want >= 1000", task.ElapsedMs)
	}
	if body.MaxSessions != 2 || body.MaxConcurrency != 2 {
		t.Fatalf("unexpected limits: %+v", body)
	}
}

func TestRequestIDReusesValidInboundAndGeneratesFallback(t *testing.T) {
	h, _ := newTestHandler(t)

	req := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("X-Request-ID", "req_client-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-ID"); got != "req_client-123" {
		t.Fatalf("X-Request-ID = %q", got)
	}
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.RequestID != "req_client-123" {
		t.Fatalf("body request_id = %q", body.RequestID)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("X-Request-ID", "bad id!")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	got := rec.Header().Get("X-Request-ID")
	if !strings.HasPrefix(got, "req_") || got == "bad id!" {
		t.Fatalf("generated X-Request-ID = %q", got)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.RequestID != got {
		t.Fatalf("body request_id = %q, header = %q", body.RequestID, got)
	}
}

func TestErrorResponseIncludesUsedMode(t *testing.T) {
	rec := httptest.NewRecorder()
	rw := &statusWriter{ResponseWriter: rec, requestID: "req_mode"}
	h, _ := newTestHandler(t)
	h.writeError(rw, &fetch.APIError{
		HTTPStatus: 403,
		Code:       "blocked",
		Message:    "blocked",
		UsedMode:   "http",
	})
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.UsedMode != "http" || body.RequestID != "req_mode" {
		t.Fatalf("unexpected error response: %+v", body)
	}
}
