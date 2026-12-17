package httpapi

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cffa-as/xfetch-social/internal/fetch"
)

var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

type inflightTask struct {
	RequestID  string
	Kind       string
	TargetHost string
	SessionID  string
	StartedAt  time.Time
}

type taskRegistry struct {
	mu    sync.Mutex
	tasks map[string]inflightTask
}

func newTaskRegistry() *taskRegistry {
	return &taskRegistry{tasks: make(map[string]inflightTask)}
}

func (r *taskRegistry) add(t inflightTask) {
	r.mu.Lock()
	r.tasks[t.RequestID] = t
	r.mu.Unlock()
}

func (r *taskRegistry) remove(requestID string) {
	r.mu.Lock()
	delete(r.tasks, requestID)
	r.mu.Unlock()
}

func (r *taskRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tasks)
}

func (r *taskRegistry) snapshot(now time.Time) []inflightTaskView {
	r.mu.Lock()
	items := make([]inflightTask, 0, len(r.tasks))
	for _, t := range r.tasks {
		items = append(items, t)
	}
	r.mu.Unlock()
	sort.Slice(items, func(i, j int) bool {
		if items[i].StartedAt.Equal(items[j].StartedAt) {
			return items[i].RequestID < items[j].RequestID
		}
		return items[i].StartedAt.Before(items[j].StartedAt)
	})
	views := make([]inflightTaskView, 0, len(items))
	for _, t := range items {
		elapsed := now.Sub(t.StartedAt)
		if elapsed < 0 {
			elapsed = 0
		}
		views = append(views, inflightTaskView{
			RequestID:  t.RequestID,
			Kind:       t.Kind,
			TargetHost: t.TargetHost,
			SessionID:  t.SessionID,
			StartedAt:  t.StartedAt.UTC().Format(time.RFC3339Nano),
			ElapsedMs:  elapsed.Milliseconds(),
		})
	}
	return views
}

type inflightTaskView struct {
	RequestID  string `json:"request_id"`
	Kind       string `json:"kind"`
	TargetHost string `json:"target_host,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	StartedAt  string `json:"started_at"`
	ElapsedMs  int64  `json:"elapsed_ms"`
}

type statusResponse struct {
	OK               bool               `json:"ok"`
	InflightCount    int                `json:"inflight_count"`
	Inflight         []inflightTaskView `json:"inflight"`
	Sessions         int                `json:"sessions"`
	MaxSessions      int                `json:"max_sessions"`
	ConcurrencyInUse int                `json:"concurrency_in_use"`
	MaxConcurrency   int                `json:"max_concurrency"`
	Now              string             `json:"now"`
}

type httpMetricKey struct {
	Method string
	Path   string
	Status string
}

type durationKey struct {
	Method string
	Path   string
}

type histogram struct {
	Buckets []float64
	Counts  []uint64 // cumulative per bucket
	Count   uint64
	Sum     float64
}

type metrics struct {
	mu            sync.Mutex
	httpRequests  map[httpMetricKey]uint64
	scrapeSuccess uint64
	scrapeErrors  map[string]uint64
	durations     map[durationKey]*histogram
}

func newMetrics() *metrics {
	return &metrics{
		httpRequests: make(map[httpMetricKey]uint64),
		scrapeErrors: make(map[string]uint64),
		durations:    make(map[durationKey]*histogram),
	}
}

func normalizePath(path string) string {
	switch path {
	case "/healthz", "/v2/scrape", "/metrics", "/status":
		return path
	default:
		return "other"
	}
}

func (m *metrics) observeHTTP(method, path string, status int, dur time.Duration) {
	method = strings.ToUpper(method)
	path = normalizePath(path)
	statusStr := strconv.Itoa(status)
	seconds := dur.Seconds()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.httpRequests[httpMetricKey{Method: method, Path: path, Status: statusStr}]++
	key := durationKey{Method: method, Path: path}
	h := m.durations[key]
	if h == nil {
		h = &histogram{
			Buckets: append([]float64(nil), durationBuckets...),
			Counts:  make([]uint64, len(durationBuckets)),
		}
		m.durations[key] = h
	}
	for i, b := range h.Buckets {
		if seconds <= b {
			h.Counts[i]++
		}
	}
	h.Count++
	h.Sum += seconds
}

func (m *metrics) observeScrapeSuccess() {
	m.mu.Lock()
	m.scrapeSuccess++
	m.mu.Unlock()
}

func (m *metrics) observeScrapeError(code string) {
	if code == "" {
		code = "unknown"
	}
	m.mu.Lock()
	m.scrapeErrors[code]++
	m.mu.Unlock()
}

func (m *metrics) render(stats fetch.Stats, inflight int) string {
	m.mu.Lock()
	httpRequests := make(map[httpMetricKey]uint64, len(m.httpRequests))
	for k, v := range m.httpRequests {
		httpRequests[k] = v
	}
	scrapeSuccess := m.scrapeSuccess
	scrapeErrors := make(map[string]uint64, len(m.scrapeErrors))
	for k, v := range m.scrapeErrors {
		scrapeErrors[k] = v
	}
	durations := make(map[durationKey]histogram, len(m.durations))
	for k, v := range m.durations {
		durations[k] = histogram{
			Buckets: append([]float64(nil), v.Buckets...),
			Counts:  append([]uint64(nil), v.Counts...),
			Count:   v.Count,
			Sum:     v.Sum,
		}
	}
	m.mu.Unlock()

	var b strings.Builder
	b.WriteString("# HELP xfetch_inflight_requests Number of /v2/scrape requests currently in flight.\n")
	b.WriteString("# TYPE xfetch_inflight_requests gauge\n")
	fmt.Fprintf(&b, "xfetch_inflight_requests %d\n", inflight)
	b.WriteString("# HELP xfetch_sessions Number of retained browser sessions.\n")
	b.WriteString("# TYPE xfetch_sessions gauge\n")
	fmt.Fprintf(&b, "xfetch_sessions %d\n", stats.Sessions)
	b.WriteString("# HELP xfetch_max_sessions Configured maximum retained browser sessions.\n")
	b.WriteString("# TYPE xfetch_max_sessions gauge\n")
	fmt.Fprintf(&b, "xfetch_max_sessions %d\n", stats.MaxSessions)
	b.WriteString("# HELP xfetch_concurrency_in_use Number of concurrency slots currently in use.\n")
	b.WriteString("# TYPE xfetch_concurrency_in_use gauge\n")
	fmt.Fprintf(&b, "xfetch_concurrency_in_use %d\n", stats.ConcurrencyInUse)
	b.WriteString("# HELP xfetch_max_concurrency Configured maximum concurrent scrapes.\n")
	b.WriteString("# TYPE xfetch_max_concurrency gauge\n")
	fmt.Fprintf(&b, "xfetch_max_concurrency %d\n", stats.MaxConcurrency)

	b.WriteString("# HELP xfetch_scrape_success_total Total successful scrape requests.\n")
	b.WriteString("# TYPE xfetch_scrape_success_total counter\n")
	fmt.Fprintf(&b, "xfetch_scrape_success_total %d\n", scrapeSuccess)
	b.WriteString("# HELP xfetch_scrape_errors_total Total scrape errors by error code.\n")
	b.WriteString("# TYPE xfetch_scrape_errors_total counter\n")
	codes := make([]string, 0, len(scrapeErrors))
	for code := range scrapeErrors {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		fmt.Fprintf(&b, "xfetch_scrape_errors_total{code=%q} %d\n", escapeLabel(code), scrapeErrors[code])
	}

	b.WriteString("# HELP xfetch_http_requests_total Total HTTP requests handled.\n")
	b.WriteString("# TYPE xfetch_http_requests_total counter\n")
	reqKeys := make([]httpMetricKey, 0, len(httpRequests))
	for k := range httpRequests {
		reqKeys = append(reqKeys, k)
	}
	sort.Slice(reqKeys, func(i, j int) bool {
		if reqKeys[i].Method != reqKeys[j].Method {
			return reqKeys[i].Method < reqKeys[j].Method
		}
		if reqKeys[i].Path != reqKeys[j].Path {
			return reqKeys[i].Path < reqKeys[j].Path
		}
		return reqKeys[i].Status < reqKeys[j].Status
	})
	for _, k := range reqKeys {
		fmt.Fprintf(&b, "xfetch_http_requests_total{method=%q,path=%q,status=%q} %d\n",
			escapeLabel(k.Method), escapeLabel(k.Path), escapeLabel(k.Status), httpRequests[k])
	}

	b.WriteString("# HELP xfetch_http_request_duration_seconds HTTP request duration in seconds.\n")
	b.WriteString("# TYPE xfetch_http_request_duration_seconds histogram\n")
	durKeys := make([]durationKey, 0, len(durations))
	for k := range durations {
		durKeys = append(durKeys, k)
	}
	sort.Slice(durKeys, func(i, j int) bool {
		if durKeys[i].Method != durKeys[j].Method {
			return durKeys[i].Method < durKeys[j].Method
		}
		return durKeys[i].Path < durKeys[j].Path
	})
	for _, k := range durKeys {
		h := durations[k]
		labels := fmt.Sprintf("method=%q,path=%q", escapeLabel(k.Method), escapeLabel(k.Path))
		for i, bucket := range h.Buckets {
			fmt.Fprintf(&b, "xfetch_http_request_duration_seconds_bucket{%s,le=%q} %d\n",
				labels, formatFloat(bucket), h.Counts[i])
		}
		fmt.Fprintf(&b, "xfetch_http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, h.Count)
		fmt.Fprintf(&b, "xfetch_http_request_duration_seconds_sum{%s} %s\n", labels, formatFloat(h.Sum))
		fmt.Fprintf(&b, "xfetch_http_request_duration_seconds_count{%s} %d\n", labels, h.Count)
	}
	return b.String()
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func escapeLabel(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
