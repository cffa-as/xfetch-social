// Package httpapi exposes the health and scrape HTTP endpoints.
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cffa-as/xfetch-social/internal/fetch"
)

const maxBodyBytes = 1 << 20

// Handler serves the health, scrape, metrics and status HTTP endpoints.
type Handler struct {
	svc     *fetch.Service
	token   string
	metrics *metrics
	tasks   *taskRegistry

	logMu sync.Mutex
}

// NewHandler creates the HTTP handler.
func NewHandler(svc *fetch.Service, token string) *Handler {
	return &Handler{
		svc:     svc,
		token:   token,
		metrics: newMetrics(),
		tasks:   newTaskRegistry(),
	}
}

type statusWriter struct {
	http.ResponseWriter
	status    int
	wrote     bool
	errCode   string
	requestID string
}

func (w *statusWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.status = code
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rid := requestIDFromRequest(r)
	rw := &statusWriter{ResponseWriter: w, status: http.StatusOK, requestID: rid}
	rw.Header().Set("X-Request-ID", rid)

	defer func() {
		if rec := recover(); rec != nil {
			if !rw.wrote {
				h.writeError(rw, &fetch.APIError{
					HTTPStatus: http.StatusInternalServerError,
					Code:       "internal_error",
					Message:    "internal server error",
				})
			}
		}
		dur := time.Since(start)
		h.metrics.observeHTTP(r.Method, r.URL.Path, rw.status, dur)
		h.logRequest(rid, r, rw, dur)
	}()

	switch r.URL.Path {
	case "/healthz":
		h.healthz(rw, r)
	case "/v1/scrape":
		h.scrape(rw, r, rid)
	case "/metrics":
		h.metricsEndpoint(rw, r)
	case "/status":
		h.statusEndpoint(rw, r)
	default:
		http.NotFound(rw, r)
	}
}

func (h *Handler) healthz(w *statusWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	health := h.svc.CheckHealth(ctx)
	status := http.StatusOK
	if !health.OK {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, health)
}

func (h *Handler) metricsEndpoint(w *statusWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authorized(r) {
		h.writeError(w, unauthorizedError())
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, h.metrics.render(h.svc.Stats(), h.tasks.count()))
}

func (h *Handler) statusEndpoint(w *statusWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authorized(r) {
		h.writeError(w, unauthorizedError())
		return
	}
	now := time.Now()
	stats := h.svc.Stats()
	inflight := h.tasks.snapshot(now)
	writeJSON(w, http.StatusOK, statusResponse{
		OK:               true,
		InflightCount:    len(inflight),
		Inflight:         inflight,
		Sessions:         stats.Sessions,
		MaxSessions:      stats.MaxSessions,
		ConcurrencyInUse: stats.ConcurrencyInUse,
		MaxConcurrency:   stats.MaxConcurrency,
		Now:              now.UTC().Format(time.RFC3339Nano),
	})
}

func (h *Handler) scrape(w *statusWriter, r *http.Request, requestID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authorized(r) {
		h.writeError(w, unauthorizedError())
		return
	}

	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer body.Close()
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	var req fetch.Request
	if err := dec.Decode(&req); err != nil {
		msg := "invalid request body: " + err.Error()
		if strings.Contains(err.Error(), "request body too large") {
			msg = "request body too large"
		}
		h.metrics.observeScrapeError("bad_params")
		h.writeError(w, &fetch.APIError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "bad_params",
			Message:    truncate(msg, 500),
		})
		return
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		h.metrics.observeScrapeError("bad_params")
		h.writeError(w, &fetch.APIError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "bad_params",
			Message:    "request body must contain a single JSON object",
		})
		return
	}

	kind := "scrape_new"
	if req.SessionID != "" {
		if req.CloseSession {
			kind = "session_close"
		} else {
			kind = "session_continue"
		}
	}
	targetHost := ""
	if req.URL != "" {
		if u, err := url.Parse(req.URL); err == nil {
			targetHost = u.Hostname()
		}
	}
	h.tasks.add(inflightTask{
		RequestID:  requestID,
		Kind:       kind,
		TargetHost: targetHost,
		SessionID:  req.SessionID,
		StartedAt:  time.Now(),
	})
	defer h.tasks.remove(requestID)

	result, apiErr := h.svc.Scrape(r.Context(), req)
	if apiErr != nil {
		h.metrics.observeScrapeError(apiErr.Code)
		h.writeError(w, apiErr)
		return
	}
	h.metrics.observeScrapeSuccess()
	writeJSON(w, http.StatusOK, result)
}

func unauthorizedError() *fetch.APIError {
	return &fetch.APIError{
		HTTPStatus: http.StatusUnauthorized,
		Code:       "unauthorized",
		Message:    "missing or invalid Authorization bearer token",
	}
}

func (h *Handler) authorized(r *http.Request) bool {
	if h.token == "" {
		return false
	}
	expected := "Bearer " + h.token
	actual := r.Header.Get("Authorization")
	if len(actual) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

type errorDetail struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Retryable    bool   `json:"retryable"`
	TargetStatus int    `json:"target_status,omitempty"`
	RetryAfterS  int    `json:"retry_after_s,omitempty"`
}

type errorResponse struct {
	Success   bool        `json:"success"`
	RequestID string      `json:"request_id,omitempty"`
	UsedMode  string      `json:"used_mode,omitempty"`
	Error     errorDetail `json:"error"`
	Status    int         `json:"status,omitempty"`
	SessionID string      `json:"session_id,omitempty"`
}

func (h *Handler) writeError(w *statusWriter, e *fetch.APIError) {
	w.errCode = e.Code
	resp := errorResponse{
		Success:   false,
		RequestID: w.requestID,
		UsedMode:  e.UsedMode,
		Error: errorDetail{
			Code:         e.Code,
			Message:      e.Message,
			Retryable:    e.Retryable,
			TargetStatus: e.TargetStatus,
			RetryAfterS:  e.RetryAfterS,
		},
		Status:    e.TargetStatus,
		SessionID: e.SessionID,
	}
	writeJSON(w, e.HTTPStatus, resp)
}

func writeJSON(w *statusWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) logRequest(rid string, r *http.Request, w *statusWriter, dur time.Duration) {
	health := h.svc.Health()
	entry := map[string]interface{}{
		"ts":           time.Now().UTC().Format(time.RFC3339Nano),
		"request_id":   rid,
		"method":       r.Method,
		"path":         r.URL.Path,
		"status":       w.status,
		"duration_ms":  dur.Milliseconds(),
		"sessions":     health.Sessions,
		"max_sessions": health.MaxSessions,
	}
	if w.errCode != "" {
		entry["error_code"] = w.errCode
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	h.logMu.Lock()
	_, _ = os.Stdout.Write(append(line, '\n'))
	h.logMu.Unlock()
}

func requestIDFromRequest(r *http.Request) string {
	id := r.Header.Get("X-Request-ID")
	if validRequestID(id) {
		return id
	}
	return newRequestID()
}

func validRequestID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '-', '.', '_', '~':
			continue
		}
		return false
	}
	return true
}

func newRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("req_%x", time.Now().UnixNano())
	}
	return "req_" + hex.EncodeToString(buf)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
