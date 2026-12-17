package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/cffa-as/xfetch-social/internal/blocked"
	"github.com/cffa-as/xfetch-social/internal/htmlmd"
)

const maxHTTPResponseBytes = 10 << 20

var errRedirectNotAllowed = errors.New("redirect target is not allowed")

// fetchHTTP fetches a raw HTML response without starting Chromium or executing JavaScript.
func (s *Service) fetchHTTP(ctx context.Context, req Request) (interface{}, *APIError) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return nil, badParams("invalid url")
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	if strings.TrimSpace(req.Cookie) != "" {
		httpReq.Header.Set("Cookie", req.Cookie)
	}
	if ua := strings.TrimSpace(s.cfg.UserAgent); ua != "" {
		httpReq.Header.Set("User-Agent", ua)
	}

	client := s.httpClientWithRedirects(ctx)
	resp, err := client.Do(httpReq)
	if err != nil {
		if errors.Is(err, errRedirectNotAllowed) {
			return nil, &APIError{HTTPStatus: 400, Code: "bad_params", Message: "redirect target is not allowed"}
		}
		if isTimeout(ctx, err) {
			return nil, timeoutError("HTTP request timed out", "")
		}
		return nil, &APIError{
			HTTPStatus: 502,
			Code:       "retryable",
			Message:    "HTTP request failed: " + truncate(err.Error(), 200),
			Retryable:  true,
		}
	}
	defer resp.Body.Close()

	headers := flattenHeaders(resp.Header)
	finalURL := req.URL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if resp.StatusCode == http.StatusNotModified {
		out := notModifiedResponse(finalURL, headers, nil)
		out.UsedMode = fetchModeHTTP
		return out, nil
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes+1))
	if err != nil {
		if isTimeout(ctx, err) {
			return nil, timeoutError("HTTP response timed out", "")
		}
		return nil, &APIError{
			HTTPStatus: 502,
			Code:       "retryable",
			Message:    "HTTP response read failed: " + truncate(err.Error(), 200),
			Retryable:  true,
		}
	}
	if len(bodyBytes) > maxHTTPResponseBytes {
		return nil, &APIError{
			HTTPStatus: 413,
			Code:       "too_large",
			Message:    fmt.Sprintf("response body exceeds %d bytes", maxHTTPResponseBytes),
		}
	}

	status := resp.StatusCode
	html := string(bodyBytes)
	if !acceptableStatus(status) {
		return nil, mapPageError(status, finalURL, headers, html, "")
	}
	if blocked.LooksBlocked(status, finalURL, html) {
		return nil, blockedError(status, "")
	}

	out := &ScrapeResponse{
		Success:     true,
		Status:      status,
		FinalURL:    finalURL,
		Headers:     slimHeaders(headers),
		NotModified: false,
		SessionID:   nil,
		UsedMode:    fetchModeHTTP,
	}
	n := staticVisibleTextLen(html)
	hasMarkup := hasHTMLMarkup(html)
	out.shellLike = status != http.StatusNoContent && hasMarkup && n < lowVisibleContentThreshold
	if out.shellLike {
		out.Warnings = append(out.Warnings, "low_visible_content")
	}
	if req.Format == "html" {
		h := html
		out.HTML = &h
	} else {
		md, err := htmlmd.ToMarkdown(html)
		if err != nil {
			return nil, &APIError{HTTPStatus: 500, Code: "internal_error", Message: truncate(err.Error(), 300)}
		}
		out.Markdown = &md
	}
	return out, nil
}

func (s *Service) httpClientWithRedirects(ctx context.Context) *http.Client {
	client := *s.httpClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if err := validateTargetURL(ctx, next.URL.String()); err != nil {
			return fmt.Errorf("%w: %v", errRedirectNotAllowed, err)
		}
		if len(via) > 0 {
			prev := via[len(via)-1].URL
			if !strings.EqualFold(prev.Scheme, next.URL.Scheme) || !strings.EqualFold(prev.Host, next.URL.Host) {
				next.Header.Del("Authorization")
				next.Header.Del("Proxy-Authorization")
				next.Header.Del("Cookie")
			}
		}
		return nil
	}
	return &client
}

func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}
