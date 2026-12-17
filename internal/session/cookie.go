package session

import (
	"net"
	"net/url"
	"strings"

	"github.com/go-rod/rod/lib/proto"
	"golang.org/x/net/publicsuffix"
)

// ParseCookieHeader parses a Cookie request header string into CDP cookie params.
// Domain cookies are scoped to the registrable parent domain; IPs and localhost use URL scoping.
func ParseCookieHeader(cookie, targetURL string) ([]*proto.NetworkCookieParam, error) {
	u, err := url.Parse(targetURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, nil
	}
	domain := cookieDomain(u.Hostname())
	secure := u.Scheme == "https"
	urlScope := u.Scheme + "://" + u.Host

	var result []*proto.NetworkCookieParam
	for _, part := range strings.Split(cookie, ";") {
		if !strings.Contains(part, "=") {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		name := strings.TrimSpace(kv[0])
		value := strings.TrimSpace(kv[1])
		if name == "" {
			continue
		}
		c := &proto.NetworkCookieParam{
			Name:  name,
			Value: value,
		}
		if domain != "" {
			c.Domain = domain
			c.Path = "/"
			c.Secure = secure
		} else {
			c.URL = urlScope
		}
		result = append(result, c)
	}
	return result, nil
}

func cookieDomain(hostname string) string {
	host := strings.ToLower(strings.Trim(strings.TrimSpace(hostname), "."))
	if host == "" || host == "localhost" || net.ParseIP(host) != nil {
		return ""
	}
	root, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return "." + host
	}
	return "." + root
}
