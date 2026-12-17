package fetch

import (
	"context"
	stdhtml "html"
	"regexp"
	"strings"
	"unicode"
)

var (
	staticScriptStyleRE = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>|<style\b[^>]*>.*?</style>|<noscript\b[^>]*>.*?</noscript>`)
	staticTagRE         = regexp.MustCompile(`(?s)<[^>]*>`)
)

func hasHTMLMarkup(s string) bool {
	lower := strings.ToLower(s)
	for _, marker := range []string{"<html", "<body", "<script", "<div", "<!doctype", "<p>", "<h1"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func staticVisibleTextLen(s string) int {
	stripped := staticScriptStyleRE.ReplaceAllString(s, " ")
	stripped = staticTagRE.ReplaceAllString(stripped, " ")
	stripped = stdhtml.UnescapeString(stripped)
	n := 0
	for _, r := range stripped {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func looksLikeJSShell(s string) bool {
	return hasHTMLMarkup(s) && staticVisibleTextLen(s) < lowVisibleContentThreshold
}

// shouldFallbackToBrowser decides whether an auto-mode HTTP attempt should be retried in Chromium.
func shouldFallbackToBrowser(ctx context.Context, resp interface{}, apiErr *APIError) bool {
	if ctx.Err() != nil {
		return false
	}
	if apiErr != nil {
		if apiErr.Code == "blocked" {
			return true
		}
		return apiErr.Code == "retryable" && apiErr.TargetStatus == 0
	}
	r, ok := resp.(*ScrapeResponse)
	if !ok || r == nil || r.NotModified {
		return false
	}
	return r.shellLike
}
