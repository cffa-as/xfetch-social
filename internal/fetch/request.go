package fetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/cffa-as/xfetch-social/internal/action"
)

const (
	defaultTimeoutMs = 60000
	minTimeoutMs     = 1000
	maxTimeoutMs     = 300000
	maxWaitMs        = 30000

	fetchModeAuto    = "auto"
	fetchModeBrowser = "browser"
	fetchModeHTTP    = "http"
)

// Request is the JSON request body for POST /v1/scrape.
type Request struct {
	URL          string            `json:"url,omitempty"`
	Format       string            `json:"format,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Cookie       string            `json:"cookie,omitempty"`
	KeepSession  bool              `json:"keep_session,omitempty"`
	SessionID    string            `json:"session_id,omitempty"`
	Actions      []action.Action   `json:"actions,omitempty"`
	CloseSession bool              `json:"close_session,omitempty"`
	TimeoutMs    *int              `json:"timeout_ms,omitempty"`
	WaitMs       int               `json:"wait_ms,omitempty"`
	FetchMode    string            `json:"fetch_mode,omitempty"`
}

func (r *Request) needsBrowser() bool {
	return r.WaitMs > 0 || len(r.Actions) > 0 || r.KeepSession || r.SessionID != "" || r.CloseSession
}

func (r *Request) timeoutMs() int {
	if r.TimeoutMs == nil {
		return defaultTimeoutMs
	}
	return *r.TimeoutMs
}

func (r *Request) timeout() time.Duration {
	return time.Duration(r.timeoutMs()) * time.Millisecond
}

// Validate normalizes defaults and checks the request contract.
func (r *Request) Validate(ctx context.Context) *APIError {
	if r.Format == "" {
		r.Format = "markdown"
	}
	if r.Format != "html" && r.Format != "markdown" {
		return badParams("format must be html or markdown")
	}
	if r.FetchMode == "" {
		r.FetchMode = fetchModeAuto
	}
	switch r.FetchMode {
	case fetchModeAuto, fetchModeBrowser, fetchModeHTTP:
	default:
		return badParams("fetch_mode must be auto, browser or http")
	}
	if r.TimeoutMs != nil {
		ms := *r.TimeoutMs
		if ms < minTimeoutMs || ms > maxTimeoutMs {
			return badParams(fmt.Sprintf("timeout_ms must be between %d and %d", minTimeoutMs, maxTimeoutMs))
		}
	}
	if r.WaitMs < 0 || r.WaitMs > maxWaitMs {
		return badParams(fmt.Sprintf("wait_ms must be between 0 and %d", maxWaitMs))
	}
	if r.FetchMode == fetchModeHTTP {
		if r.WaitMs > 0 {
			return badParams("wait_ms requires browser rendering")
		}
		if len(r.Actions) > 0 {
			return badParams("actions require browser rendering")
		}
		if r.KeepSession || r.SessionID != "" || r.CloseSession {
			return badParams("sessions require browser rendering")
		}
	}
	headers := make(map[string]string, len(r.Headers))
	for k, v := range r.Headers {
		lower := strings.ToLower(k)
		if lower != "if-none-match" && lower != "if-modified-since" {
			return badParams("only If-None-Match and If-Modified-Since headers are allowed")
		}
		headers[k] = v
	}
	r.Headers = headers

	if r.URL != "" && r.SessionID != "" {
		return badParams("url and session_id are mutually exclusive")
	}
	if r.CloseSession && r.SessionID == "" {
		return badParams("close_session requires session_id")
	}
	if r.URL == "" && r.SessionID == "" {
		return badParams("url or session_id is required")
	}
	if r.CloseSession && len(r.Actions) > 0 {
		return badParams("close_session cannot be combined with actions")
	}
	if r.CloseSession && r.KeepSession {
		return badParams("close_session cannot be combined with keep_session")
	}
	if err := action.ValidateAll(r.Actions); err != nil {
		return badParams(err.Error())
	}
	if r.URL != "" {
		if err := validateTargetURL(ctx, r.URL); err != nil {
			return badParams(err.Error())
		}
	}
	return nil
}

func badParams(msg string) *APIError {
	return &APIError{HTTPStatus: 400, Code: "bad_params", Message: msg}
}

func validateTargetURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("url must be http or https")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errors.New("url host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedIP(ip) {
			return errors.New("url host is not allowed")
		}
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil {
		return nil
	}
	for _, addr := range addrs {
		if isDisallowedIP(addr.IP) {
			return errors.New("url host resolves to a disallowed address")
		}
	}
	return nil
}

func isDisallowedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}
