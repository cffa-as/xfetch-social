package blocked

import "testing"

func TestLooksBlocked(t *testing.T) {
	cases := []struct {
		name   string
		status int
		url    string
		html   string
		want   bool
	}{
		{"ok page", 200, "https://example.com/list", "<html><body>账号列表</body></html>", false},
		{"hidden script marker ignored", 200, "https://example.com/list", `<html><script>var captcha = "x";</script><body>hello</body></html>`, false},
		{"style marker ignored", 200, "https://example.com/list", `<style>.captcha{}</style><body>hello</body>`, false},
		{"status 403", 403, "https://example.com/", "", true},
		{"risk url", 200, "https://example.com/website-login/error?redirect=x", "", true},
		{"login host", 200, "https://passport.example.com/login", "", true},
		{"query login on normal host", 200, "https://example.com/search?q=login", "<body>results</body>", false},
		{"body marker", 200, "https://example.com/", "<html><body>请完成安全验证</body></html>", true},
		{"verify human", 200, "https://example.com/", "<body>Verify you are human</body>", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LooksBlocked(tc.status, tc.url, tc.html); got != tc.want {
				t.Fatalf("LooksBlocked() = %v, want %v", got, tc.want)
			}
		})
	}
}
