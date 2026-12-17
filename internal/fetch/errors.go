package fetch

// APIError is a client-facing error with an HTTP status and stable error code.
type APIError struct {
	HTTPStatus   int
	Code         string
	Message      string
	Retryable    bool
	TargetStatus int
	RetryAfterS  int
	SessionID    string
	UsedMode     string
}

func (e *APIError) Error() string {
	return e.Code + ": " + e.Message
}
