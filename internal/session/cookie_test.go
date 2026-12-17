package session

import "testing"

func TestParseCookieHeader(t *testing.T) {
	cookies, err := ParseCookieHeader("a1=abc; web_session=xyz=1;  bad; =empty", "https://www.xiaohongshu.com/search_result")
	if err != nil {
		t.Fatal(err)
	}
	if len(cookies) != 2 {
		t.Fatalf("got %d cookies, want 2", len(cookies))
	}
	if cookies[0].Name != "a1" || cookies[0].Value != "abc" {
		t.Fatalf("unexpected first cookie: %+v", cookies[0])
	}
	if cookies[1].Value != "xyz=1" {
		t.Fatalf("value with '=' should be preserved, got %q", cookies[1].Value)
	}
	for _, c := range cookies {
		if c.Domain != ".xiaohongshu.com" || c.Path != "/" || !c.Secure {
			t.Fatalf("unexpected scoping: %+v", c)
		}
	}
}

func TestParseCookieHeaderMultiPartSuffix(t *testing.T) {
	cookies, _ := ParseCookieHeader("sid=1", "http://www.example.co.uk/page")
	if len(cookies) != 1 {
		t.Fatal("expected one cookie")
	}
	if cookies[0].Domain != ".example.co.uk" || cookies[0].Secure {
		t.Fatalf("unexpected cookie: %+v", cookies[0])
	}
}

func TestParseCookieHeaderLocalhostAndIP(t *testing.T) {
	for _, target := range []string{"http://localhost:8080/x", "http://127.0.0.1:9000/y"} {
		cookies, _ := ParseCookieHeader("sid=1", target)
		if len(cookies) != 1 {
			t.Fatalf("%s: expected one cookie", target)
		}
		if cookies[0].Domain != "" || cookies[0].URL == "" {
			t.Fatalf("%s: expected URL-scoped cookie, got %+v", target, cookies[0])
		}
	}
}
