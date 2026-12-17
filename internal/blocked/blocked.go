// Package blocked detects generic login walls, captcha and risk-control pages.
package blocked

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	scriptStyleRE = regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>`)
	bodyMarkers   = []string{
		"captcha",
		"安全验证",
		"请完成安全验证",
		"请完成验证",
		"人机验证",
		"verify you are human",
		"robot check",
		"访问过于频繁",
		"安全限制",
		"当前网络存在风险",
		"浏览器运行环境异常",
		"请切换可靠网络",
	}
	authHostParts = []string{"passport", "login", "signin", "captcha"}
)

// LooksBlocked reports whether a page is a generic blocked/login/captcha page.
// Site-specific rules belong to callers, not this service.
func LooksBlocked(status int, finalURL, html string) bool {
	if status == 401 || status == 403 {
		return true
	}
	lowerURL := strings.ToLower(finalURL)
	if strings.Contains(lowerURL, "/website-login/error") ||
		strings.Contains(lowerURL, "error_code=300012") ||
		strings.Contains(lowerURL, "error_code=300015") {
		return true
	}
	if strings.Contains(lowerURL, "captcha") || strings.Contains(lowerURL, "login") {
		host := ""
		if u, err := url.Parse(finalURL); err == nil {
			host = strings.ToLower(u.Hostname())
		}
		for _, part := range authHostParts {
			if strings.Contains(host, part) {
				return true
			}
		}
	}
	body := strings.ToLower(scriptStyleRE.ReplaceAllString(html, " "))
	for _, marker := range bodyMarkers {
		if strings.Contains(body, marker) {
			return true
		}
	}
	return false
}
