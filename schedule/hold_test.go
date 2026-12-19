package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type heldDelegate func()

func (heldDelegate) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "delegate_to_hrn"} }
func (heldDelegate) Effect() tool.Effect     { return tool.DelegateEffect }
func (f heldDelegate) Run(context.Context, json.RawMessage) (string, error) {
	f()
	return "ran", nil
}

// A job that answers into a chat honours that chat's hold; a local job has no chat to hold it.
func TestPromptJobHonoursItsChatsHold(t *testing.T) {
	r, now := fixture(t)
	ran := 0
	reg := &tool.Registry{}
	if err := reg.Add(heldDelegate(func() { ran++ })); err != nil {
		t.Fatal(err)
	}
	r.Loop = &loop.Loop{Tools: reg, Provider: fakeModel(func(_ context.Context, req provider.Request) (provider.Response, error) {
		if len(req.Messages) == 1 {
			return provider.Response{Content: []provider.Block{{Type: "tool_use", ID: "call", Name: "delegate_to_hrn", Input: json.RawMessage(`{}`)}}}, nil
		}
		return provider.Response{Content: []provider.Block{{Type: "text", Text: "done"}}}, nil
	})}
	r.Deliver = func(context.Context, Target, string) error { return nil }
	if _, err := r.Store.Memory.SetDelegationHold("owner", "echo", "chat", true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target Target
		ran    int
		note   bool
	}{
		{Target{Channel: "echo", Chat: "chat"}, 0, true},
		{Target{}, 1, false},
	} {
		j, err := r.Store.Add(Job{Spec: "every 1m", Kind: "prompt", Prompt: "check the build", Target: tc.target}, *now)
		if err != nil {
			t.Fatal(err)
		}
		run, err := r.RunLocal(context.Background(), j.ID)
		if err != nil || ran != tc.ran || strings.Contains(run.Output, loop.HeldNote) != tc.note {
			t.Fatalf("target %+v: ran = %d, output %q, %v", tc.target, ran, run.Output, err)
		}
	}
}
