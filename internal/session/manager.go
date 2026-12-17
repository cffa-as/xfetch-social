// Package session manages persistent browser sessions, their concurrency gate, and idle eviction.
package session

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cffa-as/xfetch-social/internal/browser"
	"github.com/cffa-as/xfetch-social/internal/config"
)

// ErrTooManySessions means max_sessions is reached and every session is active.
var ErrTooManySessions = errors.New("max sessions reached and all sessions are active")

// Session is a retained incognito page.
type Session struct {
	ID   string
	Page *browser.Page

	lock     chan struct{}
	lastUsed time.Time // protected by Manager.mu
	active   int       // protected by Manager.mu
	closed   int32     // atomic
}

// NewSession wraps an existing page as a retained session.
func NewSession(id string, page *browser.Page) *Session {
	lock := make(chan struct{}, 1)
	lock <- struct{}{}
	return &Session{ID: id, Page: page, lock: lock}
}

// Lock serializes operations on this session and respects ctx cancellation.
func (s *Session) Lock(ctx context.Context) error {
	select {
	case <-s.lock:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Unlock releases the per-session operation lock.
func (s *Session) Unlock() {
	s.lock <- struct{}{}
}

// Closed reports whether the session has been closed or removed.
func (s *Session) Closed() bool {
	return atomic.LoadInt32(&s.closed) == 1
}

func (s *Session) markClosed() {
	atomic.StoreInt32(&s.closed, 1)
}

// Manager owns sessions and the global scrape concurrency semaphore.
type Manager struct {
	cfg config.Config

	mu       sync.Mutex
	sessions map[string]*Session
	closed   bool

	sem  chan struct{}
	stop chan struct{}
	done chan struct{}

	stopOnce sync.Once
}

// New creates a session manager.
func New(cfg config.Config) *Manager {
	return &Manager{
		cfg:      cfg,
		sessions: make(map[string]*Session),
		sem:      make(chan struct{}, cfg.MaxConcurrency),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// StartCleanup starts the background idle-session reaper.
func (m *Manager) StartCleanup() {
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-ticker.C:
				m.reapIdle()
			}
		}
	}()
}

// Stop reaps all sessions and stops background cleanup.
func (m *Manager) Stop() {
	m.stopOnce.Do(func() { close(m.stop) })
	<-m.done
	m.closeAll()
}

// Acquire takes one global concurrency slot, respecting ctx.
func (m *Manager) Acquire(ctx context.Context) error {
	select {
	case m.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release returns one global concurrency slot.
func (m *Manager) Release() {
	<-m.sem
}

// GetActive looks up a session and marks it active so cleanup/eviction will not close it.
func (m *Manager) GetActive(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil || s.Closed() {
		return nil
	}
	s.active++
	return s
}

// DoneActive clears an active marker added by GetActive.
func (m *Manager) DoneActive(s *Session) {
	m.mu.Lock()
	if s.active > 0 {
		s.active--
	}
	m.mu.Unlock()
}

// Touch updates the session's last-used time.
func (m *Manager) Touch(s *Session) {
	m.mu.Lock()
	s.lastUsed = time.Now()
	m.mu.Unlock()
}

// Put stores a new session, evicting the oldest idle session if needed.
// The returned evicted session (if any) must be closed by the caller.
func (m *Manager) Put(s *Session) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("session manager is closed")
	}
	var evicted *Session
	if len(m.sessions) >= m.cfg.MaxSessions {
		var oldest *Session
		for _, candidate := range m.sessions {
			if candidate.active > 0 || candidate.Closed() {
				continue
			}
			if oldest == nil || candidate.lastUsed.Before(oldest.lastUsed) {
				oldest = candidate
			}
		}
		if oldest == nil {
			return nil, ErrTooManySessions
		}
		delete(m.sessions, oldest.ID)
		oldest.markClosed()
		evicted = oldest
	}
	s.lastUsed = time.Now()
	m.sessions[s.ID] = s
	return evicted, nil
}

// Remove deletes a session from the map and marks it closed. Caller closes its page.
func (m *Manager) Remove(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return nil
	}
	delete(m.sessions, id)
	s.markClosed()
	return s
}

// Count returns the current number of sessions.
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// MaxSessions returns the configured session cap.
func (m *Manager) MaxSessions() int {
	return m.cfg.MaxSessions
}

// InUse returns the number of concurrency slots currently occupied.
func (m *Manager) InUse() int {
	return len(m.sem)
}

// MaxConcurrency returns the configured concurrency cap.
func (m *Manager) MaxConcurrency() int {
	return m.cfg.MaxConcurrency
}

func (m *Manager) reapIdle() {
	cutoff := time.Now().Add(-time.Duration(m.cfg.SessionIdleSeconds) * time.Second)
	var expired []*Session
	m.mu.Lock()
	for id, s := range m.sessions {
		if s.active == 0 && !s.Closed() && s.lastUsed.Before(cutoff) {
			delete(m.sessions, id)
			s.markClosed()
			expired = append(expired, s)
		}
	}
	m.mu.Unlock()
	for _, s := range expired {
		_ = s.Page.Close()
	}
}

func (m *Manager) closeAll() {
	m.mu.Lock()
	m.closed = true
	all := make([]*Session, 0, len(m.sessions))
	for id, s := range m.sessions {
		delete(m.sessions, id)
		s.markClosed()
		all = append(all, s)
	}
	m.mu.Unlock()
	for _, s := range all {
		_ = s.Page.Close()
	}
}
