// Command e2e runs real-site end-to-end smoke tests against a running xfetch-social service.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const keyword = "AI客服"

type actionPayload struct {
	Type     string `json:"type"`
	Selector string `json:"selector,omitempty"`
	State    string `json:"state,omitempty"`
}

type scrapeRequest struct {
	URL       string          `json:"url,omitempty"`
	Format    string          `json:"format,omitempty"`
	FetchMode string          `json:"fetch_mode,omitempty"`
	Cookie    string          `json:"cookie,omitempty"`
	WaitMs    int             `json:"wait_ms,omitempty"`
	Actions   []actionPayload `json:"actions,omitempty"`
	TimeoutMs int             `json:"timeout_ms,omitempty"`
}

type scrapeError struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Retryable    bool   `json:"retryable"`
	TargetStatus int    `json:"target_status"`
}

type scrapeResponse struct {
	Success  bool         `json:"success"`
	Status   int          `json:"status"`
	FinalURL string       `json:"final_url"`
	UsedMode string       `json:"used_mode"`
	HTML     string       `json:"html"`
	Markdown string       `json:"markdown"`
	Warnings []string     `json:"warnings"`
	Error    *scrapeError `json:"error"`
}

type testCase struct {
	name    string
	payload scrapeRequest
	check   func(resp *scrapeResponse) (string, error)
}

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "xfetch-social service address")
	configPath := flag.String("config", "", "service YAML config; used to read Bearer token")
	weiboCookieFile := flag.String("weibo-cookie-file", "", "optional Weibo Cookie header file")
	xiaohongshuCookieFile := flag.String("xiaohongshu-cookie-file", "", "optional Xiaohongshu Cookie header file")
	maimaiCookieFile := flag.String("maimai-cookie-file", "", "optional Maimai Cookie header file")
	timeoutMs := flag.Int("timeout-ms", 90000, "per-request timeout_ms passed to /v1/scrape")
	outputDir := flag.String("output-dir", "", "optional directory to save returned HTML/Markdown")
	flag.Parse()

	if strings.TrimSpace(*configPath) == "" {
		fmt.Fprintln(os.Stderr, "-config is required")
		os.Exit(2)
	}
	token, err := readToken(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	weiboCookie, err := readOptionalCookie(*weiboCookieFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	xhsCookie, err := readOptionalCookie(*xiaohongshuCookieFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	maimaiCookie, err := readOptionalCookie(*maimaiCookieFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	if *outputDir != "" {
		if err := os.MkdirAll(*outputDir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create output dir: %v\n", err)
			os.Exit(2)
		}
	}

	cases, skipped := buildCases(weiboCookie, xhsCookie, maimaiCookie, *timeoutMs)
	for _, name := range skipped {
		reason := "--weibo-cookie-file"
		if strings.HasPrefix(name, "xiaohongshu-") {
			reason = "--xiaohongshu-cookie-file"
		} else if strings.HasPrefix(name, "maimai-") {
			reason = "--maimai-cookie-file"
		}
		fmt.Printf("[SKIP] %s: %s not provided\n", name, reason)
	}

	httpTimeoutSeconds := *timeoutMs/1000 + 30
	if httpTimeoutSeconds < 120 {
		httpTimeoutSeconds = 120
	}
	httpTimeout := time.Duration(httpTimeoutSeconds) * time.Second
	client := &http.Client{Timeout: httpTimeout}
	passed, failed := 0, 0
	for _, tc := range cases {
		started := time.Now()
		resp, err := scrape(client, *baseURL, token, tc.payload)
		if err == nil {
			var detail string
			detail, err = tc.check(resp)
			if err == nil {
				if *outputDir != "" {
					if err := saveOutput(*outputDir, tc.name, resp); err != nil {
						err = fmt.Errorf("save output: %w", err)
					}
				}
				if err == nil {
					fmt.Printf("[PASS] %s: status=%d mode=%s %s (%.1fs)\n",
						tc.name, resp.Status, resp.UsedMode, detail, time.Since(started).Seconds())
					passed++
					continue
				}
			}
		}
		fmt.Printf("[FAIL] %s: %v (%.1fs)\n", tc.name, err, time.Since(started).Seconds())
		failed++
	}

	fmt.Printf("summary: passed=%d failed=%d skipped=%d\n", passed, failed, len(skipped))
	if failed > 0 {
		os.Exit(1)
	}
}

var tokenRE = regexp.MustCompile(`(?m)^token\s*:\s*(.+?)\s*$`)

func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read config: %w", err)
	}
	m := tokenRE.FindSubmatch(b)
	if m == nil {
		return "", fmt.Errorf("token not found in config: %s", path)
	}
	token := strings.Trim(strings.TrimSpace(string(m[1])), `"'`)
	if token == "" {
		return "", fmt.Errorf("token is empty in config: %s", path)
	}
	return token, nil
}

func readOptionalCookie(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read cookie file: %w", err)
	}
	cookie := strings.TrimSpace(string(b))
	if cookie == "" {
		return "", fmt.Errorf("cookie file is empty: %s", path)
	}
	return cookie, nil
}

func scrape(client *http.Client, baseURL, token string, payload scrapeRequest) (*scrapeResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/scrape", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.Header.Get("X-Request-ID") == "" {
		return nil, fmt.Errorf("HTTP %d: missing X-Request-ID response header", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var data scrapeResponse
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("HTTP %d: invalid JSON response", resp.StatusCode)
	}
	if resp.StatusCode >= 300 || !data.Success {
		if data.Error != nil {
			return nil, fmt.Errorf("HTTP %d: %s: %s", resp.StatusCode, data.Error.Code, data.Error.Message)
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	return &data, nil
}

func saveOutput(dir, name string, resp *scrapeResponse) error {
	if resp.HTML != "" {
		return os.WriteFile(filepath.Join(dir, name+".html"), []byte(resp.HTML), 0o644)
	}
	if resp.Markdown != "" {
		return os.WriteFile(filepath.Join(dir, name+".md"), []byte(resp.Markdown), 0o644)
	}
	return nil
}

func buildCases(weiboCookie, xhsCookie, maimaiCookie string, timeoutMs int) ([]testCase, []string) {
	kw := url.QueryEscape(keyword)
	cases := []testCase{
		{
			name: "bilibili-upuser",
			payload: scrapeRequest{
				URL:       "https://search.bilibili.com/upuser?keyword=" + kw,
				Format:    "html",
				FetchMode: "browser",
				TimeoutMs: timeoutMs,
			},
			check: checkBiliUpuser,
		},
		{
			name: "bilibili-all-auto",
			payload: scrapeRequest{
				URL:       "https://search.bilibili.com/all?keyword=" + kw,
				Format:    "html",
				FetchMode: "auto",
				WaitMs:    1000,
				TimeoutMs: timeoutMs,
			},
			check: checkBiliAll,
		},
	}
	var skipped []string

	if weiboCookie != "" {
		cases = append(cases,
			testCase{
				name: "weibo-user",
				payload: scrapeRequest{
					URL:       "https://s.weibo.com/user?q=" + kw,
					Format:    "html",
					FetchMode: "browser",
					Cookie:    weiboCookie,
					TimeoutMs: timeoutMs,
				},
				check: checkWeiboUser,
			},
			testCase{
				name: "weibo-weibo",
				payload: scrapeRequest{
					URL:       "https://s.weibo.com/weibo?q=" + kw,
					Format:    "html",
					FetchMode: "browser",
					Cookie:    weiboCookie,
					TimeoutMs: timeoutMs,
				},
				check: checkWeiboWeibo,
			},
		)
	} else {
		skipped = append(skipped, "weibo-user", "weibo-weibo")
	}

	if xhsCookie != "" {
		cases = append(cases, testCase{
			name: "xiaohongshu-search",
			payload: scrapeRequest{
				URL:       "https://www.xiaohongshu.com/search_result?keyword=" + kw,
				Format:    "html",
				FetchMode: "browser",
				Cookie:    xhsCookie,
				Actions: []actionPayload{
					{Type: "click", Selector: "#user"},
					{Type: "wait_for_selector", Selector: ".user-list-item", State: "visible"},
				},
				TimeoutMs: timeoutMs,
			},
			check: checkXiaohongshuSearch,
		})
	} else {
		skipped = append(skipped, "xiaohongshu-search")
	}

	if maimaiCookie != "" {
		cases = append(cases, testCase{
			name: "maimai-feed-http",
			payload: scrapeRequest{
				URL:       "https://maimai.cn/web/search_center?highlight=true&query=" + kw + "&type=feed",
				Format:    "html",
				FetchMode: "http",
				Cookie:    maimaiCookie,
				TimeoutMs: timeoutMs,
			},
			check: checkMaimaiFeedHTTP,
		})
	} else {
		skipped = append(skipped, "maimai-feed-http")
	}

	cases = append(cases,
		testCase{
			name: "company-example-http",
			payload: scrapeRequest{
				URL:       "https://example.com",
				Format:    "html",
				FetchMode: "http",
				TimeoutMs: timeoutMs,
			},
			check: checkExampleHTML,
		},
		testCase{
			name: "company-example-auto",
			payload: scrapeRequest{
				URL:       "https://example.com",
				Format:    "markdown",
				TimeoutMs: timeoutMs,
			},
			check: checkExampleMarkdown,
		},
		testCase{
			name: "company-anthropic-pricing-auto",
			payload: scrapeRequest{
				URL:       "https://anthropic.com/pricing",
				Format:    "html",
				FetchMode: "auto",
				TimeoutMs: timeoutMs,
			},
			check: checkAnthropicPricing,
		},
		testCase{
			name: "company-apple-browser",
			payload: scrapeRequest{
				URL:       "https://www.apple.com.cn/",
				Format:    "html",
				FetchMode: "browser",
				TimeoutMs: timeoutMs,
			},
			check: checkAppleBrowser,
		},
	)
	return cases, skipped
}

func checkStatus(resp *scrapeResponse, want int) error {
	if resp.Status != want {
		return fmt.Errorf("expected status %d, got %d", want, resp.Status)
	}
	return nil
}

func checkMode(resp *scrapeResponse, want string) error {
	if resp.UsedMode != want {
		return fmt.Errorf("expected used_mode=%q, got %q", want, resp.UsedMode)
	}
	return nil
}

func checkBasic(key string, html string, minLen int) error {
	if len(html) < minLen {
		return fmt.Errorf("html too short: %d < %d", len(html), minLen)
	}
	if !strings.Contains(html, key) {
		return fmt.Errorf("keyword %q not found in html", key)
	}
	return nil
}

func uniqueMatches(re *regexp.Regexp, s string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		if len(m) > 1 {
			out[m[1]] = struct{}{}
		}
	}
	return out
}

var (
	biliUserRE  = regexp.MustCompile(`space\.bilibili\.com/(\d+)`)
	biliVideoRE = regexp.MustCompile(`www\.bilibili\.com/video/(BV[0-9A-Za-z]+)`)
	weiboNameRE = regexp.MustCompile(`(?s)<a[^>]+class="[^"]*\bname\b[^"]*"[^>]*>(.*?)</a>`)
	weiboCardRE = regexp.MustCompile(`class="[^"]*card-wrap`)
	weiboTagRE  = regexp.MustCompile(`<[^>]+>`)
	xhsUserRE   = regexp.MustCompile(`xiaohongshu\.com/user/profile/([0-9a-zA-Z]+)`)
)

func checkBiliUpuser(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "browser"); err != nil {
		return "", err
	}
	if err := checkBasic(keyword, resp.HTML, 10000); err != nil {
		return "", err
	}
	users := uniqueMatches(biliUserRE, resp.HTML)
	if len(users) < 5 {
		return "", fmt.Errorf("expected >=5 bilibili users, got %d", len(users))
	}
	return fmt.Sprintf("users=%d", len(users)), nil
}

func checkBiliAll(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "browser"); err != nil {
		return "", err
	}
	if err := checkBasic(keyword, resp.HTML, 10000); err != nil {
		return "", err
	}
	videos := uniqueMatches(biliVideoRE, resp.HTML)
	if len(videos) < 5 {
		return "", fmt.Errorf("expected >=5 bilibili videos, got %d", len(videos))
	}
	return fmt.Sprintf("videos=%d", len(videos)), nil
}

func checkWeiboUser(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "browser"); err != nil {
		return "", err
	}
	if err := checkBasic(keyword, resp.HTML, 10000); err != nil {
		return "", err
	}
	count := 0
	for _, m := range weiboNameRE.FindAllStringSubmatch(resp.HTML, -1) {
		if len(m) > 1 {
			name := strings.TrimSpace(weiboTagRE.ReplaceAllString(m[1], " "))
			if name != "" {
				count++
			}
		}
	}
	if count < 5 {
		return "", fmt.Errorf("expected >=5 weibo users, got %d", count)
	}
	return fmt.Sprintf("users=%d", count), nil
}

func checkWeiboWeibo(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "browser"); err != nil {
		return "", err
	}
	if err := checkBasic(keyword, resp.HTML, 10000); err != nil {
		return "", err
	}
	cards := len(weiboCardRE.FindAllString(resp.HTML, -1))
	if cards < 5 {
		return "", fmt.Errorf("expected >=5 weibo cards, got %d", cards)
	}
	return fmt.Sprintf("cards=%d", cards), nil
}

func checkXiaohongshuSearch(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "browser"); err != nil {
		return "", err
	}
	if err := checkBasic(keyword, resp.HTML, 10000); err != nil {
		return "", err
	}
	users := uniqueMatches(xhsUserRE, resp.HTML)
	if len(users) < 3 {
		return "", fmt.Errorf("expected >=3 xiaohongshu users, got %d", len(users))
	}
	return fmt.Sprintf("users=%d", len(users)), nil
}

func checkMaimaiFeedHTTP(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "http"); err != nil {
		return "", err
	}
	if len(resp.HTML) < 10000 {
		return "", fmt.Errorf("html too short: %d", len(resp.HTML))
	}
	if !strings.Contains(resp.HTML, "share_data") || !strings.Contains(resp.HTML, "company") {
		return "", errors.New("maimai share_data/company not found in html")
	}
	companies := strings.Count(resp.HTML, "company")
	return fmt.Sprintf("html=%d company_refs=%d", len(resp.HTML), companies), nil
}

func checkExampleHTML(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "http"); err != nil {
		return "", err
	}
	if err := checkBasic("Example Domain", resp.HTML, 300); err != nil {
		return "", err
	}
	return fmt.Sprintf("html=%d", len(resp.HTML)), nil
}

func checkExampleMarkdown(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "http"); err != nil {
		return "", err
	}
	if !strings.Contains(resp.Markdown, "Example Domain") {
		return "", errors.New("Example Domain not found in markdown")
	}
	if len(resp.Markdown) < 100 {
		return "", fmt.Errorf("markdown too short: %d", len(resp.Markdown))
	}
	return fmt.Sprintf("markdown=%d", len(resp.Markdown)), nil
}

func checkAnthropicPricing(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "http"); err != nil {
		return "", err
	}
	if len(resp.HTML) < 10000 {
		return "", fmt.Errorf("html too short: %d", len(resp.HTML))
	}
	if !strings.Contains(resp.HTML, "Claude") && !strings.Contains(resp.HTML, "Anthropic") {
		return "", errors.New("Claude/Anthropic not found in html")
	}
	if !strings.HasSuffix(resp.FinalURL, "/pricing") && !strings.Contains(resp.FinalURL, "/pricing?") {
		return "", fmt.Errorf("unexpected final_url: %s", resp.FinalURL)
	}
	return fmt.Sprintf("html=%d final_url=%s", len(resp.HTML), resp.FinalURL), nil
}

func checkAppleBrowser(resp *scrapeResponse) (string, error) {
	if err := checkStatus(resp, 200); err != nil {
		return "", err
	}
	if err := checkMode(resp, "browser"); err != nil {
		return "", err
	}
	if len(resp.HTML) < 50000 {
		return "", fmt.Errorf("html too short: %d", len(resp.HTML))
	}
	if !strings.Contains(resp.HTML, "Apple") && !strings.Contains(resp.HTML, "苹果") {
		return "", errors.New("Apple/苹果 not found in html")
	}
	return fmt.Sprintf("html=%d", len(resp.HTML)), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
