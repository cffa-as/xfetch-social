package fetch

// ScrapeResponse is the success response for new fetches and session continuations.
type ScrapeResponse struct {
	Success     bool              `json:"success"`
	Status      int               `json:"status"`
	FinalURL    string            `json:"final_url"`
	Headers     map[string]string `json:"headers"`
	HTML        *string           `json:"html"`
	Markdown    *string           `json:"markdown"`
	Body        *string           `json:"body,omitempty"`
	NotModified bool              `json:"not_modified"`
	SessionID   *string           `json:"session_id"`
	Warnings    []string          `json:"warnings,omitempty"`
	UsedMode    string            `json:"used_mode,omitempty"`

	shellLike bool
}

// CloseResponse is returned when close_session is requested.
type CloseResponse struct {
	Success   bool   `json:"success"`
	Closed    bool   `json:"closed"`
	SessionID string `json:"session_id"`
}

// HealthResponse is returned by GET /healthz.
type HealthResponse struct {
	OK          bool `json:"ok"`
	BrowserOK   bool `json:"browser_ok"`
	Sessions    int  `json:"sessions"`
	MaxSessions int  `json:"max_sessions"`
}

// Stats is a point-in-time snapshot used by /status and /metrics.
type Stats struct {
	Sessions         int
	MaxSessions      int
	ConcurrencyInUse int
	MaxConcurrency   int
}

func notModifiedResponse(finalURL string, headers map[string]string, sessionID *string) *ScrapeResponse {
	return &ScrapeResponse{
		Success:     true,
		Status:      304,
		FinalURL:    finalURL,
		Headers:     slimHeaders(headers),
		HTML:        nil,
		Markdown:    nil,
		NotModified: true,
		SessionID:   sessionID,
	}
}
