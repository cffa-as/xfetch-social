package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	if !body.OK || body.Sessions != 0 || body.MaxSessions != 2 {
		t.Fatalf("unexpected health body: %+v", body)
	}
}

func TestScrapeRequiresAuth(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/v2/scrape", strings.NewReader(`{"url":"https://example.com"}`))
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
	req := httptest.NewRequest(http.MethodPost, "/v2/scrape", strings.NewReader(`{"url":"https://example.com","unknown":1}`))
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
	req := httptest.NewRequest(http.MethodPost, "/v2/scrape", strings.NewReader(`{"url":"http://127.0.0.1/"}`))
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
	req := httptest.NewRequest(http.MethodPost, "/v2/scrape", strings.NewReader(big))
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
