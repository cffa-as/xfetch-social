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
	defaultTimeoutMs    = 60000
	minTimeoutMs        = 1000
	maxTimeoutMs        = 300000
	maxWaitMs           = 30000
	maxHeaderCount      = 50
	maxHeaderValueBytes = 8192

	fetchModeAuto    = "auto"
	fetchModeBrowser = "browser"
	fetchModeHTTP    = "http"

	formatHTML     = "html"
	formatMarkdown = "markdown"
	formatRaw      = "raw"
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
		r.Format = formatMarkdown
	}
	switch r.Format {
	case formatHTML, formatMarkdown, formatRaw:
	default:
		return badParams("format must be html, markdown or raw")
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
	if len(r.Headers) > maxHeaderCount {
		return badParams(fmt.Sprintf("headers must contain at most %d entries", maxHeaderCount))
	}
	headers := make(map[string]string, len(r.Headers))
	for k, v := range r.Headers {
		if !isValidHeaderName(k) {
			return badParams("invalid header name")
		}
		if strings.ContainsAny(v, "\r\n") || len(v) > maxHeaderValueBytes {
			return badParams(fmt.Sprintf("invalid value for header %s", k))
		}
		if isDeniedHeader(strings.ToLower(k)) {
			return badParams(fmt.Sprintf("header %s is not allowed", k))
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

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		}
		return false
	}
	return true
}

var deniedHeaders = map[string]bool{
	"cookie":              true,
	"set-cookie":          true,
	"host":                true,
	"content-length":      true,
	"transfer-encoding":   true,
	"connection":          true,
	"keep-alive":          true,
	"te":                  true,
	"trailer":             true,
	"upgrade":             true,
	"proxy-connection":    true,
	"proxy-authorization": true,
	"proxy-authenticate":  true,
	"forwarded":           true,
	"x-real-ip":           true,
	"x-client-ip":         true,
	"true-client-ip":      true,
	"via":                 true,
}

func isDeniedHeader(lower string) bool {
	if deniedHeaders[lower] {
		return true
	}
	return lower == "x-forwarded" || strings.HasPrefix(lower, "proxy-") || strings.HasPrefix(lower, "x-forwarded-")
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
