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
		{"scroll delta", Action{Type: "scroll", Delta: num(600)}, true},
		{"scroll missing", Action{Type: "scroll"}, false},
		{"fill ok", Action{Type: "fill_page", Selector: str("input"), Value: str("")}, true},
		{"fill missing value", Action{Type: "fill_page", Selector: str("input")}, false},
		{"enter ok", Action{Type: "enter"}, true},
		{"wait selector ok", Action{Type: "wait", WaitFor: str("selector"), Selector: str(".item")}, true},
		{"wait response ok", Action{Type: "wait", WaitFor: str("response"), Value: str("/api/")}, true},
		{"wait response missing value", Action{Type: "wait", WaitFor: str("response")}, false},
		{"wait missing wait_for", Action{Type: "wait"}, false},
		{"unknown type", Action{Type: "eval"}, false},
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
