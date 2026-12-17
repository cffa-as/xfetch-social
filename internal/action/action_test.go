package action

import "testing"

func str(s string) *string { return &s }
func num(n int) *int       { return &n }

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		a    Action
		ok   bool
	}{
		{"click ok", Action{Type: "click", Selector: str("#user")}, true},
		{"click missing selector", Action{Type: "click"}, false},
		{"scroll selector", Action{Type: "scroll", Selector: str(".list")}, true},
		{"scroll delta_y", Action{Type: "scroll", DeltaY: num(600)}, true},
		{"scroll missing", Action{Type: "scroll"}, false},
		{"fill ok", Action{Type: "fill", Selector: str("input"), Value: str("")}, true},
		{"fill missing value", Action{Type: "fill", Selector: str("input")}, false},
		{"press ok", Action{Type: "press", Key: str("Enter")}, true},
		{"press with selector", Action{Type: "press", Selector: str("input"), Key: str("Enter")}, true},
		{"press missing key", Action{Type: "press"}, false},
		{"press bad key", Action{Type: "press", Key: str("NoSuchKey")}, false},
		{"wait selector visible", Action{Type: "wait_for_selector", Selector: str(".item")}, true},
		{"wait selector attached", Action{Type: "wait_for_selector", Selector: str(".item"), State: str("attached")}, true},
		{"wait selector bad state", Action{Type: "wait_for_selector", Selector: str(".item"), State: str("gone")}, false},
		{"wait selector missing selector", Action{Type: "wait_for_selector"}, false},
		{"wait response ok", Action{Type: "wait_for_response", URLContains: str("/api/")}, true},
		{"wait response missing url", Action{Type: "wait_for_response"}, false},
		{"timeout ok", Action{Type: "click", Selector: str("#user"), TimeoutMs: num(5000)}, true},
		{"timeout too small", Action{Type: "click", Selector: str("#user"), TimeoutMs: num(0)}, false},
		{"unknown type", Action{Type: "eval"}, false},
		{"removed fill_page", Action{Type: "fill_page", Selector: str("input"), Value: str("x")}, false},
		{"click with key", Action{Type: "click", Selector: str("#x"), Key: str("Enter")}, false},
		{"fill with state", Action{Type: "fill", Selector: str("input"), Value: str("x"), State: str("visible")}, false},
		{"wait response with selector", Action{Type: "wait_for_response", URLContains: str("/api"), Selector: str("#x")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.a)
			if tc.ok && err != nil {
				t.Fatalf("expected ok, got %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
