// Package htmlmd converts page HTML to Markdown.
package htmlmd

import md "github.com/JohannesKaufmann/html-to-markdown"

// ToMarkdown converts an HTML document to Markdown using CommonMark rules.
func ToMarkdown(html string) (string, error) {
	converter := md.NewConverter("", true, nil)
	return converter.ConvertString(html)
}
