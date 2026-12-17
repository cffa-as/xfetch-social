// Package httpapi exposes the health and scrape HTTP endpoints.
package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cffa-as/xfetch-social/internal/fetch"
)

const maxBodyBytes = 1 << 20

// Handler serves GET /healthz and POST /v2/scrape.
type Handler struct {
	svc   *fetch.Service
	token string

	logMu sync.Mutex
}

// NewHandler creates the HTTP handler.
func NewHandler(svc *fetch.Service, token string) *Handler {
	return &Handler{svc: svc, token: token}
}

type statusWriter struct {
	http.ResponseWriter
	status  int
	wrote   bool
	errCode string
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
	rid := newRequestID()
	rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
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
		h.logRequest(rid, r, rw, time.Since(start))
	}()

	switch r.URL.Path {
	case "/healthz":
		h.healthz(rw, r)
	case "/v2/scrape":
		h.scrape(rw, r)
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
	writeJSON(w, http.StatusOK, h.svc.Health())
}

func (h *Handler) scrape(w *statusWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authorized(r) {
		h.writeError(w, &fetch.APIError{
			HTTPStatus: http.StatusUnauthorized,
			Code:       "unauthorized",
			Message:    "missing or invalid Authorization bearer token",
		})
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
		h.writeError(w, &fetch.APIError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "bad_params",
			Message:    truncate(msg, 500),
		})
		return
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		h.writeError(w, &fetch.APIError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "bad_params",
			Message:    "request body must contain a single JSON object",
		})
		return
	}

	result, apiErr := h.svc.Scrape(r.Context(), req)
	if apiErr != nil {
		h.writeError(w, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, result)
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
	Error     errorDetail `json:"error"`
	Status    int         `json:"status,omitempty"`
	SessionID string      `json:"session_id,omitempty"`
}

func (h *Handler) writeError(w *statusWriter, e *fetch.APIError) {
	w.errCode = e.Code
	resp := errorResponse{
		Success: false,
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

func newRequestID() string {
	buf := make([]byte, 8)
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
