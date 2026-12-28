// Package fetch orchestrates browser fetches, sessions, actions and output formatting.
package fetch

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cffa-as/xfetch-social/internal/action"
	"github.com/cffa-as/xfetch-social/internal/blocked"
	"github.com/cffa-as/xfetch-social/internal/browser"
	"github.com/cffa-as/xfetch-social/internal/config"
	"github.com/cffa-as/xfetch-social/internal/htmlmd"
	"github.com/cffa-as/xfetch-social/internal/session"
)

const (
	lowVisibleContentThreshold = 100
	maxBrowserResponseBytes    = maxHTTPResponseBytes
	healthPingTimeout          = 2 * time.Second
)

func waitBeforeRead(ctx context.Context, waitMs int) error {
	if waitMs <= 0 {
		return nil
	}
	t := time.NewTimer(time.Duration(waitMs) * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func contentWarning(status, visibleTextLen int, ok bool) string {
	if !ok || status == http.StatusNoContent || visibleTextLen >= lowVisibleContentThreshold {
		return ""
	}
	return "low_visible_content"
}

func applyContentWarnings(resp *ScrapeResponse, page *browser.Page, ctx context.Context) {
	if resp == nil || page == nil {
		return
	}
	evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	n, ok := page.VisibleTextLength(evalCtx)
	if warning := contentWarning(resp.Status, n, ok); warning != "" {
		resp.Warnings = append(resp.Warnings, warning)
	}
}

// Service owns the scrape use case.
type Service struct {
	cfg        config.Config
	browser    *browser.Manager
	sessions   *session.Manager
	httpClient *http.Client
}

// New creates a fetch service.
func New(cfg config.Config, b *browser.Manager, sessions *session.Manager) *Service {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if server := cfg.Proxy.NormalizedServer(); server != "" {
		if proxyURL, err := url.Parse(server); err == nil {
			if cfg.Proxy.HasAuth() {
				proxyURL.User = url.UserPassword(cfg.Proxy.Username, cfg.Proxy.Password)
			}
			transport.Proxy = http.ProxyURL(proxyURL)
		}
	}
	return &Service{
		cfg:        cfg,
		browser:    b,
		sessions:   sessions,
		httpClient: &http.Client{Transport: transport},
	}
}

// Health returns current liveness and session counts without touching Chromium.
func (s *Service) Health() HealthResponse {
	return HealthResponse{
		OK:          true,
		BrowserOK:   true,
		Sessions:    s.sessions.Count(),
		MaxSessions: s.sessions.MaxSessions(),
	}
}

// CheckHealth returns liveness including a bounded Chromium CDP ping.
func (s *Service) CheckHealth(ctx context.Context) HealthResponse {
	resp := s.Health()
	if s.browser == nil {
		return resp
	}
	pingCtx, cancel := context.WithTimeout(ctx, healthPingTimeout)
	defer cancel()
	if err := s.browser.Ping(pingCtx); err != nil {
		resp.OK = false
		resp.BrowserOK = false
	}
	return resp
}

// Stats returns current session and concurrency usage for observability endpoints.
func (s *Service) Stats() Stats {
	return Stats{
		Sessions:         s.sessions.Count(),
		MaxSessions:      s.sessions.MaxSessions(),
		ConcurrencyInUse: s.sessions.InUse(),
		MaxConcurrency:   s.sessions.MaxConcurrency(),
	}
}

// Scrape validates and executes one scrape request. ctx is the request context.
func (s *Service) Scrape(ctx context.Context, req Request) (interface{}, *APIError) {
	if apiErr := req.Validate(ctx); apiErr != nil {
		return nil, apiErr
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, req.timeout())
	defer cancel()
	if req.FetchMode == fetchModeHTTP {
		resp, apiErr := s.fetchHTTP(timeoutCtx, req)
		if apiErr != nil {
			apiErr.UsedMode = fetchModeHTTP
		}
		return resp, apiErr
	}
	if req.FetchMode == fetchModeAuto && !req.needsBrowser() {
		resp, apiErr := s.fetchHTTP(timeoutCtx, req)
		if shouldFallbackToBrowser(timeoutCtx, resp, apiErr) {
			resp, apiErr = s.fetchBrowser(timeoutCtx, req)
			if apiErr != nil {
				apiErr.UsedMode = fetchModeBrowser
			}
			return resp, apiErr
		}
		if apiErr != nil {
			apiErr.UsedMode = fetchModeHTTP
		}
		return resp, apiErr
	}
	resp, apiErr := s.fetchBrowser(timeoutCtx, req)
	if apiErr != nil {
		apiErr.UsedMode = fetchModeBrowser
	}
	return resp, apiErr
}

func (s *Service) fetchBrowser(ctx context.Context, req Request) (interface{}, *APIError) {
	if req.SessionID != "" {
		return s.continueSession(ctx, req)
	}
	return s.fetchNew(ctx, req)
}

func (s *Service) fetchNew(ctx context.Context, req Request) (interface{}, *APIError) {
	if err := s.sessions.Acquire(ctx); err != nil {
		return nil, timeoutError("request timed out waiting for a concurrency slot", "")
	}
	var page *browser.Page
	keepPage := false
	defer func() {
		// Release the concurrency slot before page cleanup so a stuck close cannot block new requests.
		s.sessions.Release()
		if page != nil && !keepPage {
			_ = page.Close()
		}
	}()

	cookies, _ := session.ParseCookieHeader(req.Cookie, req.URL)
	created, err := s.browser.NewPage(ctx, browser.PageOptions{
		Headers: req.Headers,
		Cookies: cookies,
	})
	if err != nil {
		if isTimeout(ctx, err) {
			return nil, timeoutError("browser page setup timed out", "")
		}
		return nil, &APIError{
			HTTPStatus: 502,
			Code:       "retryable",
			Message:    "browser setup failed: " + truncate(err.Error(), 200),
			Retryable:  true,
		}
	}
	page = created

	if err := page.Rod().Context(ctx).Navigate(req.URL); err != nil {
		if len(req.Headers) > 0 && shouldCheckNotModified(err) {
			if resp, ok := s.checkNotModified(ctx, req); ok {
				return resp, nil
			}
		}
		if isTimeout(ctx, err) {
			return nil, timeoutError("navigation timed out", "")
		}
		return nil, &APIError{
			HTTPStatus: 502,
			Code:       "retryable",
			Message:    "navigation failed: " + truncate(err.Error(), 200),
			Retryable:  true,
		}
	}
	waitLoadBestEffort(ctx, page)

	state := page.State()
	status := state.Status
	if status == 0 {
		status = 200
	}
	headers := state.Headers
	finalURL := page.URL(ctx)
	if finalURL == "" {
		finalURL = state.FinalURL
	}
	if status == 304 {
		resp := notModifiedResponse(finalURL, headers, nil)
		resp.UsedMode = fetchModeBrowser
		return resp, nil
	}

	if len(req.Actions) > 0 {
		if err := action.Run(ctx, page, req.Actions); err != nil {
			return nil, actionError(err, ctx, "")
		}
		state = page.State()
		if state.Status != 0 {
			status = state.Status
		}
		if len(state.Headers) > 0 {
			headers = state.Headers
		}
		if u := page.URL(ctx); u != "" {
			finalURL = u
		}
	}
	if err := waitBeforeRead(ctx, req.WaitMs); err != nil {
		return nil, timeoutError("request timed out while waiting before read", "")
	}

	html, err := page.HTMLWithRetry(ctx)
	if err != nil {
		return nil, actionError(err, ctx, "")
	}
	if apiErr := browserResponseTooLarge(html); apiErr != nil {
		return nil, apiErr
	}
	if !acceptableStatus(status) {
		return nil, mapPageError(status, finalURL, headers, html, "")
	}
	if blocked.LooksBlocked(status, finalURL, html) {
		return nil, blockedError(status, "")
	}

	resp := &ScrapeResponse{
		Success:     true,
		Status:      status,
		FinalURL:    finalURL,
		Headers:     slimHeaders(headers),
		NotModified: false,
		SessionID:   nil,
		UsedMode:    fetchModeBrowser,
	}
	if apiErr := setFormattedContent(resp, req.Format, html, ""); apiErr != nil {
		return nil, apiErr
	}
	applyContentWarnings(resp, page, ctx)

	if req.KeepSession {
		id := newSessionID()
		sess := session.NewSession(id, page)
		evicted, err := s.sessions.Put(sess)
		if err != nil {
			if errors.Is(err, session.ErrTooManySessions) {
				return nil, &APIError{
					HTTPStatus: 503,
					Code:       "retryable",
					Message:    "max sessions reached and all sessions are active",
					Retryable:  true,
				}
			}
			return nil, &APIError{HTTPStatus: 500, Code: "internal_error", Message: truncate(err.Error(), 300)}
		}
		if evicted != nil {
			go func(pg *browser.Page) { _ = pg.Close() }(evicted.Page)
		}
		keepPage = true
		resp.SessionID = &id
	}
	return resp, nil
}

func (s *Service) continueSession(ctx context.Context, req Request) (interface{}, *APIError) {
	sess := s.sessions.GetActive(req.SessionID)
	if sess == nil {
		return nil, sessionNotFound(req.SessionID)
	}
	defer s.sessions.DoneActive(sess)

	if err := s.sessions.Acquire(ctx); err != nil {
		return nil, timeoutError("request timed out waiting for a concurrency slot", req.SessionID)
	}
	var closePage *browser.Page
	defer func() {
		s.sessions.Release()
		if closePage != nil {
			_ = closePage.Close()
		}
	}()

	if err := sess.Lock(ctx); err != nil {
		return nil, timeoutError("session is busy or timed out", req.SessionID)
	}
	defer sess.Unlock()

	if sess.Closed() {
		return nil, sessionNotFound(req.SessionID)
	}
	defer s.sessions.Touch(sess)

	if req.CloseSession {
		removed := s.sessions.Remove(req.SessionID)
		if removed != nil {
			closePage = removed.Page
		} else {
			closePage = sess.Page
		}
		return &CloseResponse{Success: true, Closed: true, SessionID: req.SessionID}, nil
	}

	if len(req.Actions) > 0 {
		if err := action.Run(ctx, sess.Page, req.Actions); err != nil {
			return nil, actionError(err, ctx, req.SessionID)
		}
	}
	if err := waitBeforeRead(ctx, req.WaitMs); err != nil {
		return nil, timeoutError("request timed out while waiting before read", req.SessionID)
	}
	state := sess.Page.State()
	status := state.Status
	if status == 0 {
		status = 200
	}
	headers := state.Headers
	finalURL := sess.Page.URL(ctx)
	if finalURL == "" {
		finalURL = state.FinalURL
	}
	sessionID := req.SessionID
	if status == 304 {
		resp := notModifiedResponse(finalURL, headers, &sessionID)
		resp.UsedMode = fetchModeBrowser
		return resp, nil
	}

	html, err := sess.Page.HTMLWithRetry(ctx)
	if err != nil {
		return nil, actionError(err, ctx, req.SessionID)
	}
	if apiErr := browserResponseTooLarge(html); apiErr != nil {
		apiErr.SessionID = req.SessionID
		return nil, apiErr
	}
	if !acceptableStatus(status) {
		return nil, mapPageError(status, finalURL, headers, html, req.SessionID)
	}
	if blocked.LooksBlocked(status, finalURL, html) {
		return nil, blockedError(status, req.SessionID)
	}

	resp := &ScrapeResponse{
		Success:     true,
		Status:      status,
		FinalURL:    finalURL,
		Headers:     slimHeaders(headers),
		NotModified: false,
		SessionID:   &sessionID,
		UsedMode:    fetchModeBrowser,
	}
	if apiErr := setFormattedContent(resp, req.Format, html, req.SessionID); apiErr != nil {
		return nil, apiErr
	}
	applyContentWarnings(resp, sess.Page, ctx)
	return resp, nil
}

func (s *Service) checkNotModified(ctx context.Context, req Request) (*ScrapeResponse, bool) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return nil, false
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := s.httpClientWithRedirects(ctx).Do(httpReq)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		return nil, false
	}
	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[k] = vals[0]
		}
	}
	respOut := notModifiedResponse(req.URL, headers, nil)
	respOut.UsedMode = fetchModeBrowser
	return respOut, true
}

func waitLoadBestEffort(ctx context.Context, page *browser.Page) {
	d := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem < d {
			d = rem
		}
	}
	if d <= 0 {
		return
	}
	loadCtx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	_ = page.Rod().Context(loadCtx).WaitLoad()
}

func shouldCheckNotModified(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "ERR_ABORTED") || strings.Contains(msg, "ERR_HTTP_RESPONSE_CODE_FAILURE")
}

func acceptableStatus(status int) bool {
	switch status {
	case 200, 201, 202, 203, 204, 206:
		return true
	}
	return status >= 300 && status < 400
}

func mapPageError(status int, finalURL string, headers map[string]string, html, sessionID string) *APIError {
	if status == 401 || status == 403 || blocked.LooksBlocked(status, finalURL, html) {
		return blockedError(status, sessionID)
	}
	if status == 429 {
		return &APIError{
			HTTPStatus:   429,
			Code:         "rate_limited",
			Message:      "target site rate limited the request",
			Retryable:    true,
			TargetStatus: status,
			RetryAfterS:  retryAfter(headers),
			SessionID:    sessionID,
		}
	}
	if status == 404 || status == 410 {
		return &APIError{
			HTTPStatus:   404,
			Code:         "not_found",
			Message:      "target page not found",
			TargetStatus: status,
			SessionID:    sessionID,
		}
	}
	if status >= 500 || status == 408 {
		return &APIError{
			HTTPStatus:   502,
			Code:         "retryable",
			Message:      "target page returned a retryable error",
			Retryable:    true,
			TargetStatus: status,
			SessionID:    sessionID,
		}
	}
	return &APIError{
		HTTPStatus:   502,
		Code:         "retryable",
		Message:      fmt.Sprintf("target page returned HTTP %d", status),
		Retryable:    true,
		TargetStatus: status,
		SessionID:    sessionID,
	}
}

func blockedError(status int, sessionID string) *APIError {
	return &APIError{
		HTTPStatus:   403,
		Code:         "blocked",
		Message:      "target page is blocked, login-required, or captcha",
		Retryable:    false,
		TargetStatus: status,
		SessionID:    sessionID,
	}
}

func sessionNotFound(sessionID string) *APIError {
	return &APIError{
		HTTPStatus: 404,
		Code:       "session_not_found",
		Message:    "browser session not found or already expired",
		SessionID:  sessionID,
	}
}

func timeoutError(message, sessionID string) *APIError {
	return &APIError{
		HTTPStatus: 504,
		Code:       "retryable",
		Message:    message,
		Retryable:  true,
		SessionID:  sessionID,
	}
}

func actionError(err error, ctx context.Context, sessionID string) *APIError {
	if isTimeout(ctx, err) {
		return &APIError{
			HTTPStatus: 504,
			Code:       "retryable",
			Message:    "action or page read timed out",
			Retryable:  true,
			SessionID:  sessionID,
		}
	}
	return &APIError{
		HTTPStatus: 500,
		Code:       "internal_error",
		Message:    truncate(err.Error(), 300),
		SessionID:  sessionID,
	}
}

func isTimeout(ctx context.Context, err error) bool {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded")
}

func slimHeaders(headers map[string]string) map[string]string {
	return map[string]string{
		"etag":          headerGet(headers, "etag"),
		"last_modified": headerGet(headers, "last-modified"),
		"content_type":  headerGet(headers, "content-type"),
	}
}

func headerGet(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func retryAfter(headers map[string]string) int {
	value := strings.TrimSpace(headerGet(headers, "retry-after"))
	if value == "" {
		return 0
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func newSessionID() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "sess_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "sess_" + base64.RawURLEncoding.EncodeToString(buf)
}

// setFormattedContent populates body, html, or markdown according to the requested format.
func setFormattedContent(resp *ScrapeResponse, format, raw, sessionID string) *APIError {
	switch format {
	case formatRaw:
		b := raw
		resp.Body = &b
	case formatHTML:
		h := raw
		resp.HTML = &h
	default:
		md, err := htmlmd.ToMarkdown(raw)
		if err != nil {
			return &APIError{
				HTTPStatus: 500,
				Code:       "internal_error",
				Message:    truncate(err.Error(), 300),
				SessionID:  sessionID,
			}
		}
		resp.Markdown = &md
	}
	return nil
}

func browserResponseTooLarge(html string) *APIError {
	if len(html) <= maxBrowserResponseBytes {
		return nil
	}
	return &APIError{
		HTTPStatus: http.StatusRequestEntityTooLarge,
		Code:       "too_large",
		Message:    fmt.Sprintf("response body exceeds %d bytes", maxBrowserResponseBytes),
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
