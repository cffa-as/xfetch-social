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

const actionSettleDelay = 200 * time.Millisecond

// Action is one page action from a /v2/scrape request.
type Action struct {
	Type     string  `json:"type"`
	Selector *string `json:"selector,omitempty"`
	Value    *string `json:"value,omitempty"`
	Key      *string `json:"key,omitempty"`
	Delta    *int    `json:"delta,omitempty"`
	WaitFor  *string `json:"wait_for,omitempty"`
}

// Validate checks that an action is in the whitelist and has required fields.
func Validate(a Action) error {
	switch a.Type {
	case "click":
		if !nonEmpty(a.Selector) {
			return errors.New("click requires selector")
		}
	case "scroll":
		if !nonEmpty(a.Selector) && (a.Delta == nil || *a.Delta == 0) {
			return errors.New("scroll requires selector or delta")
		}
	case "fill_page":
		if !nonEmpty(a.Selector) || a.Value == nil {
			return errors.New("fill_page requires selector and value")
		}
	case "enter":
		// key is optional and defaults to Enter.
	case "wait":
		if a.WaitFor == nil || *a.WaitFor == "" {
			return errors.New("wait requires wait_for")
		}
		switch *a.WaitFor {
		case "response":
			if !nonEmpty(a.Value) {
				return errors.New("wait response requires value")
			}
		case "selector":
			if !nonEmpty(a.Selector) {
				return errors.New("wait selector requires selector")
			}
		default:
			return errors.New("wait wait_for must be selector or response")
		}
	default:
		return fmt.Errorf("unsupported action type: %s", a.Type)
	}
	return nil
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
func Run(ctx context.Context, page *rod.Page, actions []Action) error {
	for i, a := range actions {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := runOne(ctx, page, a); err != nil {
			return fmt.Errorf("actions[%d] (%s): %w", i, a.Type, err)
		}
		if err := sleepCtx(ctx, actionSettleDelay); err != nil {
			return err
		}
	}
	return nil
}

func runOne(ctx context.Context, page *rod.Page, a Action) error {
	p := page.Context(ctx)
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
		waitLoadBestEffort(ctx, page)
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
		if a.Delta != nil {
			delta = *a.Delta
		}
		return p.Mouse.Scroll(0, float64(delta), 1)

	case "fill_page":
		el, err := p.Element(*a.Selector)
		if err != nil {
			return err
		}
		el = el.Context(ctx)
		if err := el.SelectAllText(); err != nil {
			return err
		}
		return el.Input(deref(a.Value))

	case "enter":
		key := "Enter"
		if nonEmpty(a.Key) {
			key = *a.Key
		}
		k, err := keyForName(key)
		if err != nil {
			return err
		}
		if err := p.Keyboard.Type(k); err != nil {
			return err
		}
		waitLoadBestEffort(ctx, page)
		return nil

	case "wait":
		if *a.WaitFor == "selector" {
			el, err := p.Element(*a.Selector)
			if err != nil {
				return err
			}
			return el.Context(ctx).WaitVisible()
		}
		needle := *a.Value
		wait := p.EachEvent(func(e *proto.NetworkResponseReceived) bool {
			return e.Response != nil && strings.Contains(e.Response.URL, needle)
		})
		wait()
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil

	default:
		return fmt.Errorf("unsupported action type: %s", a.Type)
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
