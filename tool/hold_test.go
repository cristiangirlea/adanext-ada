package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/provider"
)

type holdTool struct {
	name   string
	effect Effect
	call   Effect // the per-call effect, as auto mode makes a delegation a write
	ran    *int
}

func (h holdTool) Spec() provider.ToolSpec                   { return provider.ToolSpec{Name: h.name} }
func (h holdTool) Effect() Effect                            { return h.effect }
func (h holdTool) EffectFor(json.RawMessage) (Effect, error) { return h.call, nil }
func (h holdTool) Run(context.Context, json.RawMessage) (string, error) {
	*h.ran++
	return "ran", nil
}

type countAsks struct{ n *int }

func (c countAsks) Ask(context.Context, approval.Request) (approval.Decision, error) {
	*c.n++
	return approval.Decision{Approved: true, By: "test"}, nil
}

func TestHeldDelegationNeitherRunsNorAsks(t *testing.T) {
	var ran, asks int
	registry := &Registry{Recorder: approval.Log(t.TempDir())}
	for _, add := range []Tool{
		holdTool{"readonly_delegate", DelegateEffect, DelegateEffect, &ran},
		holdTool{"auto_delegate", DelegateEffect, Write, &ran},
		holdTool{"other_write", Write, Write, &ran},
	} {
		if err := registry.Add(add); err != nil {
			t.Fatal(err)
		}
	}
	ctx := approval.WithApprover(t.Context(), countAsks{&asks})
	readErr := errors.New("disk gone")
	for _, tc := range []struct {
		name string
		held func() (bool, error)
		text string
	}{
		{"held", func() (bool, error) { return true, nil }, "until they send /release"},
		{"unreadable", func() (bool, error) { return false, readErr }, "could not read whether delegation is on hold"},
	} {
		held := WithDelegationHold(ctx, tc.held)
		for _, name := range []string{"readonly_delegate", "auto_delegate"} {
			_, err := registry.Run(held, name, json.RawMessage(`{}`))
			if !errors.Is(err, ErrHeld) || !strings.Contains(err.Error(), tc.text) || strings.Contains(err.Error(), "disk gone") {
				t.Errorf("%s %s: %v", tc.name, name, err)
			}
		}
		// The hold keeps back delegation only; other writes still go through approval.
		if out, err := registry.Run(held, "other_write", json.RawMessage(`{}`)); err != nil || out != "ran" {
			t.Errorf("%s other_write = %q, %v", tc.name, out, err)
		}
	}
	if ran != 2 || asks != 2 {
		t.Fatalf("ran = %d, asks = %d; want only the two other writes", ran, asks)
	}
	// The hold is read at each call: one context sees a hold set and lifted during its turn.
	on := false
	live := WithDelegationHold(ctx, func() (bool, error) { return on, nil })
	for _, step := range []bool{true, false} {
		on = step
		_, err := registry.Run(live, "readonly_delegate", json.RawMessage(`{}`))
		if errors.Is(err, ErrHeld) != step {
			t.Fatalf("hold %t: %v", step, err)
		}
	}
	lifted := WithDelegationHold(ctx, func() (bool, error) { return false, nil })
	for _, c := range []context.Context{ctx, lifted} {
		if out, err := registry.Run(c, "readonly_delegate", json.RawMessage(`{}`)); err != nil || out != "ran" {
			t.Fatalf("delegation without a hold = %q, %v", out, err)
		}
	}
}
