// Package browser owns the Chromium process and per-request incognito contexts/pages.
package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cffa-as/xfetch-social/internal/config"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

const (
	viewportWidth       = 1365
	viewportHeight      = 900
	locale              = "zh-CN"
	pageCloseTimeout    = 3 * time.Second
	maxTrackedResponses = 1024
)

// Manager starts and owns the single Chromium instance.
type Manager struct {
	cfg config.Config

	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
	closed   bool
}

// New creates a browser manager. Start must be called before NewPage.
func New(cfg config.Config) *Manager {
	return &Manager{cfg: cfg}
}

// Start launches Chromium in headed mode (under Xvfb in Docker) and connects to it.
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.browser != nil {
		return nil
	}
	if m.closed {
		return errors.New("browser manager is closed")
	}

	bin := strings.TrimSpace(m.cfg.ChromiumPath)
	if bin == "" {
		found, err := findChromium()
		if err != nil {
			return err
		}
		bin = found
	}

	l := launcher.New().
		Headless(false).
		NoSandbox(true).
		Bin(bin).
		Delete("enable-automation").
		Set("disable-gpu").
		Set("disable-dev-shm-usage").
		Set("disable-blink-features", "AutomationControlled")
	if server := m.cfg.Proxy.NormalizedServer(); server != "" {
		l.Proxy(server)
		if bypass := strings.TrimSpace(m.cfg.Proxy.Bypass); bypass != "" {
			l.Set("proxy-bypass-list", bypass)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	l = l.Context(ctx)
	controlURL, err := l.Launch()
	if err != nil {
		return fmt.Errorf("launch chromium: %w", err)
	}
	b := rod.New().ControlURL(controlURL).NoDefaultDevice()
	if err := b.Connect(); err != nil {
		l.Kill()
		return fmt.Errorf("connect chromium: %w", err)
	}
	m.launcher = l
	m.browser = b
	return nil
}

// Close closes Chromium and cleans up its temporary profile.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	b := m.browser
	l := m.launcher
	m.browser = nil
	m.launcher = nil
	m.mu.Unlock()

	var err error
	if b != nil {
		done := make(chan error, 1)
		go func() { done <- b.Close() }()
		select {
		case err = <-done:
		case <-time.After(pageCloseTimeout):
			err = errors.New("browser close timed out")
		}
	}
	if l != nil {
		l.Kill()
		l.Cleanup()
	}
	return err
}

// Ping checks whether Chromium is still reachable over CDP.
func (m *Manager) Ping(ctx context.Context) error {
	m.mu.Lock()
	b := m.browser
	m.mu.Unlock()
	if b == nil {
		return errors.New("browser is not started")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := (proto.BrowserGetVersion{}).Call(b.Context(ctx)); err != nil {
		return fmt.Errorf("chromium ping failed: %w", err)
	}
	return nil
}

// Watch periodically pings Chromium and reports an error after consecutive failures.
func (m *Manager) Watch(ctx context.Context, interval, timeout time.Duration, maxFailures int) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		if err := watchLoop(ctx, interval, timeout, maxFailures, m.Ping); err != nil {
			errCh <- err
		}
	}()
	return errCh
}

func watchLoop(ctx context.Context, interval, timeout time.Duration, maxFailures int, ping func(context.Context) error) error {
	if maxFailures < 1 {
		maxFailures = 1
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, timeout)
			err := ping(pingCtx)
			cancel()
			if err == nil {
				failures = 0
				continue
			}
			if ctx.Err() != nil {
				return nil
			}
			failures++
			if failures >= maxFailures {
				return fmt.Errorf("browser watchdog failed after %d checks: %w", failures, err)
			}
		}
	}
}

func findChromium() (string, error) {
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("chromium executable not found; set chromium_path in config")
}

// PageOptions contains per-page setup values.
type PageOptions struct {
	Headers map[string]string
	Cookies []*proto.NetworkCookieParam
}

// State is the latest main-frame document response observed for a page.
type State struct {
	Status   int
	Headers  map[string]string
	FinalURL string
}

// Page wraps an incognito Chromium context and its single page.
type Page struct {
	rodPage   *rod.Page
	incognito *rod.Browser

	mainFrameID proto.PageFrameID

	headers    map[string]string
	mainOrigin string

	proxyUsername string
	proxyPassword string
	proxyAuth     bool

	mu            sync.RWMutex
	state         State
	responses     []string
	responseCount int

	done      chan struct{}
	stopTrack sync.Once
	closeOnce sync.Once
	closeErr  error
}

// VisibleTextLength returns the rendered visible text length outside whitespace.
// It is best-effort and returns ok=false when evaluation fails.
func (p *Page) VisibleTextLength(ctx context.Context) (int, bool) {
	res, err := p.rodPage.Context(ctx).Eval(`() => {
		if (!document.body) return 0;
		return (document.body.innerText || '').replace(/\s+/g, '').length;
	}`)
	if err != nil || res == nil {
		return 0, false
	}
	return res.Value.Int(), true
}

// NewPage creates an isolated incognito context/page and applies page settings.
// Response tracking is started before this method returns.
func (m *Manager) NewPage(ctx context.Context, opts PageOptions) (*Page, error) {
	m.mu.Lock()
	root := m.browser
	m.mu.Unlock()
	if root == nil {
		return nil, errors.New("browser is not started")
	}

	incognito, err := root.Context(ctx).Incognito()
	if err != nil {
		return nil, fmt.Errorf("create incognito context: %w", err)
	}
	p, err := incognito.Context(ctx).Page(proto.TargetCreateTarget{})
	if err != nil {
		_ = incognito.Context(ctx).Close()
		return nil, fmt.Errorf("create page: %w", err)
	}

	proxy := m.cfg.Proxy
	ua := m.cfg.UserAgent
	documentHeaders := make(map[string]string, len(opts.Headers))
	for k, v := range opts.Headers {
		if strings.EqualFold(k, "User-Agent") {
			if strings.TrimSpace(v) != "" {
				ua = v
			}
			continue
		}
		documentHeaders[k] = v
	}
	pg := &Page{
		rodPage:       p,
		incognito:     incognito,
		headers:       documentHeaders,
		proxyUsername: proxy.Username,
		proxyPassword: proxy.Password,
		proxyAuth:     proxy.HasAuth(),
		done:          make(chan struct{}),
	}
	rp := p.Context(ctx)

	fail := func(err error) (*Page, error) {
		pg.Close()
		return nil, err
	}

	if err := rp.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width:             viewportWidth,
		Height:            viewportHeight,
		DeviceScaleFactor: 1,
		Mobile:            false,
	}); err != nil {
		return fail(fmt.Errorf("set viewport: %w", err))
	}
	if err := (proto.EmulationSetLocaleOverride{Locale: locale}).Call(rp); err != nil {
		return fail(fmt.Errorf("set locale: %w", err))
	}
	if err := (proto.EmulationSetTimezoneOverride{TimezoneID: m.cfg.Timezone}).Call(rp); err != nil {
		return fail(fmt.Errorf("set timezone: %w", err))
	}
	if err := rp.SetUserAgent(&proto.NetworkSetUserAgentOverride{
		UserAgent:      ua,
		AcceptLanguage: "zh-CN,zh;q=0.9",
	}); err != nil {
		return fail(fmt.Errorf("set user agent: %w", err))
	}
	if len(opts.Cookies) > 0 {
		if err := rp.SetCookies(opts.Cookies); err != nil {
			return fail(fmt.Errorf("set cookies: %w", err))
		}
	}

	pg.mainFrameID = p.FrameID
	if tree, err := (proto.PageGetFrameTree{}).Call(rp); err == nil && tree.FrameTree != nil && tree.FrameTree.Frame != nil {
		pg.mainFrameID = tree.FrameTree.Frame.ID
	}

	// Subscribe before enabling the Network domain so no early response is lost.
	messages := p.Event()
	go pg.track(messages)
	if err := (proto.NetworkEnable{}).Call(rp); err != nil {
		return fail(fmt.Errorf("enable network events: %w", err))
	}
	if len(pg.headers) > 0 || pg.proxyAuth {
		enable := proto.FetchEnable{HandleAuthRequests: pg.proxyAuth}
		if len(pg.headers) > 0 && !pg.proxyAuth {
			enable.Patterns = []*proto.FetchRequestPattern{{
				URLPattern:   "*",
				ResourceType: proto.NetworkResourceTypeDocument,
				RequestStage: proto.FetchRequestStageRequest,
			}}
		}
		if err := enable.Call(rp); err != nil {
			return fail(fmt.Errorf("enable fetch interception: %w", err))
		}
	}
	return pg, nil
}

// Rod returns the underlying rod page.
func (pg *Page) Rod() *rod.Page {
	return pg.rodPage
}

func (pg *Page) track(messages <-chan *rod.Message) {
	for {
		var msg *rod.Message
		select {
		case <-pg.done:
			return
		case m, ok := <-messages:
			if !ok {
				return
			}
			msg = m
		}
		var resp proto.NetworkResponseReceived
		if msg.Load(&resp) {
			if resp.Response != nil && resp.Response.URL != "" {
				pg.mu.Lock()
				pg.recordResponseLocked(resp.Response.URL)
				if resp.Type == proto.NetworkResourceTypeDocument &&
					(resp.FrameID == "" || resp.FrameID == pg.mainFrameID) {
					headers := make(map[string]string, len(resp.Response.Headers))
					for k, v := range resp.Response.Headers {
						headers[k] = v.Str()
					}
					pg.state.Status = resp.Response.Status
					pg.state.Headers = headers
					pg.state.FinalURL = resp.Response.URL
				}
				pg.mu.Unlock()
			}
			continue
		}
		var paused proto.FetchRequestPaused
		if msg.Load(&paused) {
			pg.continuePaused(paused)
			continue
		}
		var authRequired proto.FetchAuthRequired
		if msg.Load(&authRequired) {
			_ = (proto.FetchContinueWithAuth{
				RequestID: authRequired.RequestID,
				AuthChallengeResponse: &proto.FetchAuthChallengeResponse{
					Response: proto.FetchAuthChallengeResponseResponseProvideCredentials,
					Username: pg.proxyUsername,
					Password: pg.proxyPassword,
				},
			}).Call(pg.rodPage)
			continue
		}
		var navigated proto.PageFrameNavigated
		if msg.Load(&navigated) && navigated.Frame != nil && navigated.Frame.ParentID == "" {
			pg.mainFrameID = navigated.Frame.ID
			continue
		}
		var dialog proto.PageJavascriptDialogOpening
		if msg.Load(&dialog) {
			// Accept beforeunload/alert dialogs; downloads are not handled here.
			go func() {
				_ = (proto.PageHandleJavaScriptDialog{Accept: true}).Call(pg.rodPage)
			}()
		}
	}
}

func (pg *Page) recordResponseLocked(url string) {
	pg.responseCount++
	pg.responses = append(pg.responses, url)
	if overflow := len(pg.responses) - maxTrackedResponses; overflow > 0 {
		pg.responses = append(pg.responses[:0], pg.responses[overflow:]...)
	}
}

func (pg *Page) responseTotalLocked() int {
	if pg.responseCount < len(pg.responses) {
		return len(pg.responses)
	}
	return pg.responseCount
}

func (pg *Page) continuePaused(paused proto.FetchRequestPaused) {
	req := proto.FetchContinueRequest{RequestID: paused.RequestID}
	if len(pg.headers) > 0 && paused.Request != nil &&
		paused.ResourceType == proto.NetworkResourceTypeDocument &&
		(paused.FrameID == "" || paused.FrameID == pg.mainFrameID) {
		req.Headers = pg.mainDocumentHeaders(paused.Request)
	}
	_ = req.Call(pg.rodPage)
}

func (pg *Page) mainDocumentHeaders(r *proto.NetworkRequest) []*proto.FetchHeaderEntry {
	origin := originForURL(r.URL)
	sameOrigin := true
	if pg.mainOrigin == "" {
		pg.mainOrigin = origin
	} else if origin != pg.mainOrigin {
		sameOrigin = false
	}

	merged := make(map[string]string, len(r.Headers)+len(pg.headers))
	for k, v := range r.Headers {
		merged[k] = v.Str()
	}
	for k, v := range pg.headers {
		if !sameOrigin && isSensitiveHeader(k) {
			continue
		}
		for existing := range merged {
			if strings.EqualFold(existing, k) {
				delete(merged, existing)
			}
		}
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]*proto.FetchHeaderEntry, 0, len(keys))
	for _, k := range keys {
		entries = append(entries, &proto.FetchHeaderEntry{Name: k, Value: merged[k]})
	}
	return entries
}

func originForURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func isSensitiveHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie":
		return true
	}
	return false
}

// State returns a copy of the latest main-frame response state.
func (pg *Page) State() State {
	pg.mu.RLock()
	defer pg.mu.RUnlock()
	headers := make(map[string]string, len(pg.state.Headers))
	for k, v := range pg.state.Headers {
		headers[k] = v
	}
	return State{
		Status:   pg.state.Status,
		Headers:  headers,
		FinalURL: pg.state.FinalURL,
	}
}

// SetState replaces the tracked state (used when a session is stored).
func (pg *Page) SetState(s State) {
	headers := make(map[string]string, len(s.Headers))
	for k, v := range s.Headers {
		headers[k] = v
	}
	pg.mu.Lock()
	pg.state = State{Status: s.Status, Headers: headers, FinalURL: s.FinalURL}
	pg.mu.Unlock()
}

// ResponseIndex returns the number of response URLs observed so far.
func (pg *Page) ResponseIndex() int {
	pg.mu.RLock()
	defer pg.mu.RUnlock()
	return pg.responseTotalLocked()
}

// WaitForResponse waits for a response URL containing urlContains observed at or after from.
func (pg *Page) WaitForResponse(ctx context.Context, urlContains string, from int) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if pg.hasResponseSince(urlContains, from) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (pg *Page) hasResponseSince(urlContains string, from int) bool {
	pg.mu.RLock()
	defer pg.mu.RUnlock()
	total := pg.responseTotalLocked()
	base := total - len(pg.responses)
	start := from
	if start < base {
		start = base
	}
	if start < 0 {
		start = 0
	}
	for i := start; i < total; i++ {
		idx := i - base
		if idx >= 0 && idx < len(pg.responses) && strings.Contains(pg.responses[idx], urlContains) {
			return true
		}
	}
	return false
}

// URL returns the current document URL, preferring the live location.
func (pg *Page) URL(ctx context.Context) string {
	if res, err := pg.rodPage.Context(ctx).Eval(`() => location.href`); err == nil && res != nil {
		if u := res.Value.Str(); u != "" {
			return u
		}
	}
	if st := pg.State(); st.FinalURL != "" {
		return st.FinalURL
	}
	return ""
}

// HTMLWithRetry serializes the current main-frame DOM, retrying briefly on transient errors.
func (pg *Page) HTMLWithRetry(ctx context.Context) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		html, err := pg.rodPage.Context(ctx).HTML()
		if err == nil {
			return html, nil
		}
		lastErr = err
		if attempt == 7 {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}

	if res, err := pg.rodPage.Context(ctx).Eval(`() => document.documentElement ? document.documentElement.outerHTML : ''`); err == nil && res != nil {
		return res.Value.Str(), nil
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", nil
}

// Close disposes the incognito context with a bounded timeout. Safe to call repeatedly.
func (pg *Page) Close() error {
	pg.closeOnce.Do(func() {
		pg.stopTrack.Do(func() {
			if pg.done != nil {
				close(pg.done)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		defer cancel()
		if pg.incognito != nil {
			if err := pg.incognito.Context(ctx).Close(); err == nil {
				return
			} else {
				pg.closeErr = err
			}
		}
		if pg.rodPage != nil {
			if _, err := (proto.TargetCloseTarget{TargetID: pg.rodPage.TargetID}).Call(pg.rodPage.Context(ctx)); err != nil && pg.closeErr == nil {
				pg.closeErr = err
			}
		}
	})
	return pg.closeErr
}
