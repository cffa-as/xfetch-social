package htmlmd

import (
	"strings"
	"testing"
)

func TestToMarkdown(t *testing.T) {
	got, err := ToMarkdown(`<html><body><h1>Title</h1><p>Hello <a href="https://example.com">link</a></p><pre><code>fmt.Println("x")</code></pre></body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Title", "[link](https://example.com)", "fmt.Println"} {
		if !strings.Contains(got, want) {
			t.Fatalf("markdown %q missing %q", got, want)
		}
	}
}
