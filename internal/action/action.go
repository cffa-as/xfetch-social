// Package action defines the whitelisted page actions and their execution.
package action

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"
)

const (
	actionSettleDelay  = 200 * time.Millisecond
	maxActionTimeoutMs = 300000
)

// Page is the browser page API required by actions.
type Page interface {
	Rod() *rod.Page
	ResponseIndex() int
	WaitForResponse(ctx context.Context, urlContains string, from int) error
}

// Action is one page action from a /v1/scrape request.
type Action struct {
	Type        string  `json:"type"`
	Selector    *string `json:"selector,omitempty"`
	Value       *string `json:"value,omitempty"`
	Key         *string `json:"key,omitempty"`
	DeltaY      *int    `json:"delta_y,omitempty"`
	State       *string `json:"state,omitempty"`
	URLContains *string `json:"url_contains,omitempty"`
	TimeoutMs   *int    `json:"timeout_ms,omitempty"`
}

// Validate checks that an action is in the whitelist and has required fields.
func Validate(a Action) error {
	if a.TimeoutMs != nil && (*a.TimeoutMs < 1 || *a.TimeoutMs > maxActionTimeoutMs) {
		return fmt.Errorf("timeout_ms must be between 1 and %d", maxActionTimeoutMs)
	}
	switch a.Type {
	case "click":
		if !nonEmpty(a.Selector) {
			return errors.New("click requires selector")
		}
		if err := rejectFields(a, "value", "key", "delta_y", "state", "url_contains"); err != nil {
			return err
		}
	case "fill":
		if !nonEmpty(a.Selector) || a.Value == nil {
			return errors.New("fill requires selector and value")
		}
		if err := rejectFields(a, "key", "delta_y", "state", "url_contains"); err != nil {
			return err
		}
	case "press":
		if !nonEmpty(a.Key) {
			return errors.New("press requires key")
		}
		if _, err := keyForName(*a.Key); err != nil {
			return err
		}
		if err := rejectFields(a, "value", "delta_y", "state", "url_contains"); err != nil {
			return err
		}
	case "scroll":
		if !nonEmpty(a.Selector) && (a.DeltaY == nil || *a.DeltaY == 0) {
			return errors.New("scroll requires selector or delta_y")
		}
		if err := rejectFields(a, "value", "key", "state", "url_contains"); err != nil {
			return err
		}
	case "wait_for_selector":
		if !nonEmpty(a.Selector) {
			return errors.New("wait_for_selector requires selector")
		}
		if a.State != nil && *a.State != "" {
			if err := validateWaitState(*a.State); err != nil {
				return err
			}
		}
		if err := rejectFields(a, "value", "key", "delta_y", "url_contains"); err != nil {
			return err
		}
	case "wait_for_response":
		if !nonEmpty(a.URLContains) {
			return errors.New("wait_for_response requires url_contains")
		}
		if err := rejectFields(a, "selector", "value", "key", "delta_y", "state"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported action type: %s", a.Type)
	}
	return nil
}

func rejectFields(a Action, fields ...string) error {
	for _, field := range fields {
		if actionHasField(a, field) {
			return fmt.Errorf("%s does not support field %s", a.Type, field)
		}
	}
	return nil
}

func actionHasField(a Action, field string) bool {
	switch field {
	case "selector":
		return a.Selector != nil
	case "value":
		return a.Value != nil
	case "key":
		return a.Key != nil
	case "delta_y":
		return a.DeltaY != nil
	case "state":
		return a.State != nil
	case "url_contains":
		return a.URLContains != nil
	}
	return false
}

func validateWaitState(state string) error {
	switch state {
	case "visible", "attached", "hidden", "detached":
		return nil
	default:
		return errors.New("wait_for_selector state must be visible, attached, hidden or detached")
	}
}

// ValidateAll validates every action in order.
func ValidateAll(actions []Action) error {
	for i, a := range actions {
		if err := Validate(a); err != nil {
			return fmt.Errorf("actions[%d]: %w", i, err)
		}
	}
	return nil
}

// Run executes actions sequentially under ctx's deadline. Each action waits 200ms afterwards.
func Run(ctx context.Context, page Page, actions []Action) error {
	responseStart := page.ResponseIndex()
	for i, a := range actions {
		if err := ctx.Err(); err != nil {
			return err
		}
		actionCtx := ctx
		var cancel context.CancelFunc
		if a.TimeoutMs != nil {
			actionCtx, cancel = context.WithTimeout(ctx, time.Duration(*a.TimeoutMs)*time.Millisecond)
		}
		err := runOne(actionCtx, page, a, responseStart)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			return fmt.Errorf("actions[%d] (%s): %w", i, a.Type, err)
		}
		if err := sleepCtx(ctx, actionSettleDelay); err != nil {
			return err
		}
	}
	return nil
}

func runOne(ctx context.Context, page Page, a Action, responseStart int) error {
	p := page.Rod().Context(ctx)
	switch a.Type {
	case "click":
		el, err := p.Element(*a.Selector)
		if err != nil {
			return err
		}
		el = el.Context(ctx)
		if err := el.WaitVisible(); err != nil {
			return err
		}
		if err := el.Click(proto.InputMouseButtonLeft, 1); err != nil {
			return err
		}
		waitLoadBestEffort(ctx, page.Rod())
		return nil

	case "scroll":
		if nonEmpty(a.Selector) {
			el, err := p.Element(*a.Selector)
			if err != nil {
				return err
			}
			return el.Context(ctx).ScrollIntoView()
		}
		delta := 800
		if a.DeltaY != nil {
			delta = *a.DeltaY
		}
		return p.Mouse.Scroll(0, float64(delta), 1)

	case "fill":
		el, err := p.Element(*a.Selector)
		if err != nil {
			return err
		}
		el = el.Context(ctx)
		if err := el.WaitVisible(); err != nil {
			return err
		}
		if err := el.SelectAllText(); err != nil {
			return err
		}
		return el.Input(deref(a.Value))

	case "press":
		if nonEmpty(a.Selector) {
			el, err := p.Element(*a.Selector)
			if err != nil {
				return err
			}
			el = el.Context(ctx)
			if err := el.WaitVisible(); err != nil {
				return err
			}
			if err := el.Focus(); err != nil {
				return err
			}
		}
		k, err := keyForName(*a.Key)
		if err != nil {
			return err
		}
		if err := p.Keyboard.Type(k); err != nil {
			return err
		}
		waitLoadBestEffort(ctx, page.Rod())
		return nil

	case "wait_for_selector":
		state := "visible"
		if nonEmpty(a.State) {
			state = *a.State
		}
		return waitSelectorState(ctx, p, *a.Selector, state)

	case "wait_for_response":
		return page.WaitForResponse(ctx, *a.URLContains, responseStart)

	default:
		return fmt.Errorf("unsupported action type: %s", a.Type)
	}
}

func waitSelectorState(ctx context.Context, p *rod.Page, selector, state string) error {
	switch state {
	case "visible":
		el, err := p.Element(selector)
		if err != nil {
			return err
		}
		return el.Context(ctx).WaitVisible()
	case "attached":
		_, err := p.Element(selector)
		return err
	case "hidden":
		return p.Wait(rod.Eval(`(selector) => {
			const el = document.querySelector(selector);
			if (!el) return true;
			const style = window.getComputedStyle(el);
			return el.hidden || style.display === 'none' || style.visibility === 'hidden' ||
				!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
		}`, selector))
	case "detached":
		return p.Wait(rod.Eval(`(selector) => !document.querySelector(selector)`, selector))
	default:
		return fmt.Errorf("unsupported wait_for_selector state: %s", state)
	}
}

func waitLoadBestEffort(ctx context.Context, page *rod.Page) {
	d := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem < d {
			d = rem
		}
	}
	if d <= 0 {
		return
	}
	loadCtx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	_ = page.Context(loadCtx).WaitLoad()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func keyForName(name string) (input.Key, error) {
	switch name {
	case "Enter":
		return input.Enter, nil
	case "Escape":
		return input.Escape, nil
	case "Tab":
		return input.Tab, nil
	case "Backspace":
		return input.Backspace, nil
	case "Delete":
		return input.Delete, nil
	case "ArrowUp":
		return input.ArrowUp, nil
	case "ArrowDown":
		return input.ArrowDown, nil
	case "ArrowLeft":
		return input.ArrowLeft, nil
	case "ArrowRight":
		return input.ArrowRight, nil
	case "Home":
		return input.Home, nil
	case "End":
		return input.End, nil
	case "PageUp":
		return input.PageUp, nil
	case "PageDown":
		return input.PageDown, nil
	case "Space":
		return input.Space, nil
	}
	r := []rune(name)
	if len(r) == 1 {
		return input.Key(r[0]), nil
	}
	return 0, fmt.Errorf("unsupported key: %s", name)
}

func nonEmpty(s *string) bool {
	return s != nil && strings.TrimSpace(*s) != ""
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
