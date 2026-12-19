package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type loopProvider func(context.Context, provider.Request) (provider.Response, error)

func (loopProvider) Name() string { return "fake" }
func (p loopProvider) Complete(ctx context.Context, r provider.Request) (provider.Response, error) {
	return p(ctx, r)
}

func TestTurnBudgets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget Budget
		calls  int
	}{
		{"iteration", Budget{MaxIterations: 2}, 2},
		{"token", Budget{MaxTokens: 12}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p := loopProvider(func(_ context.Context, r provider.Request) (provider.Response, error) {
				calls++
				if r.MaxTokens != 4096 {
					t.Errorf("MaxTokens = %d", r.MaxTokens)
				}
				return provider.Response{Content: []provider.Block{{Type: "tool_use", ID: "call", Name: "unknown"}}, Usage: provider.Usage{InputTokens: 3, OutputTokens: 3}}, nil
			})
			l := Loop{Provider: p, Budget: tc.budget}
			answer, history, err := l.Turn(t.Context(), nil, "question")
			if err != nil || !strings.Contains(answer, tc.name+" budget") || calls != tc.calls {
				t.Fatalf("Turn = %q, %v, calls = %d", answer, err, calls)
			}
			last := history[len(history)-1]
			if last.Role != "assistant" || len(last.Content) != 1 || last.Content[0].Type != "text" || last.Content[0].Text != answer {
				t.Errorf("last message = %+v, want assistant stop %q", last, answer)
			}
		})
	}
}

func TestTurnToolErrors(t *testing.T) {
	calls := 0
	p := loopProvider(func(_ context.Context, r provider.Request) (provider.Response, error) {
		calls++
		if calls == 1 {
			return provider.Response{Content: []provider.Block{
				{Type: "tool_use", ID: "one", Name: "unknown"},
				{Type: "tool_use", ID: "two", Name: "also_unknown"},
			}}, nil
		}
		if len(r.Messages) != 4 || r.Messages[3].Role != "user" || len(r.Messages[3].Content) != 2 {
			t.Fatalf("messages = %+v", r.Messages)
		}
		for i, id := range []string{"one", "two"} {
			got := r.Messages[3].Content[i]
			if got.Type != "tool_result" || got.ToolUseID != id || !got.IsError || !strings.Contains(got.Text, "unknown tool") {
				t.Errorf("bad tool result: %+v", got)
			}
		}
		return provider.Response{Content: []provider.Block{{Type: "text", Text: "done"}}}, nil
	})
	history := make([]provider.Message, 2, 20)
	history[0].Role = "user"
	history[1].Role = "assistant"
	snapshot := append([]provider.Message(nil), history[:cap(history)]...)
	l := Loop{Provider: p}
	answer, got, err := l.Turn(t.Context(), history[:1], "test")
	if err != nil || answer != "done" || len(got) != 5 || !reflect.DeepEqual(history[:cap(history)], snapshot) {
		t.Fatalf("Turn = %q, %v, %v; history changed = %v", answer, got, err, !reflect.DeepEqual(history[:cap(history)], snapshot))
	}
}

func TestTurnTimeoutAndCancellation(t *testing.T) {
	p := loopProvider(func(ctx context.Context, _ provider.Request) (provider.Response, error) {
		<-ctx.Done()
		return provider.Response{}, ctx.Err()
	})
	l := Loop{Provider: p, Budget: Budget{Timeout: time.Millisecond}}
	answer, history, err := l.Turn(t.Context(), nil, "question")
	if err != nil || !strings.Contains(answer, "timeout budget") {
		t.Fatalf("timeout = %q, %v", answer, err)
	}
	if len(history) != 2 || history[1].Role != "assistant" || history[1].Content[0].Text != answer {
		t.Fatalf("history after a timeout in the first call = %+v", history)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := l.Turn(ctx, nil, "question"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
}

type loopTool func(context.Context) (string, error)

func (loopTool) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "fake_tool"} }
func (loopTool) Effect() tool.Effect     { return tool.Read }
func (f loopTool) Run(ctx context.Context, _ json.RawMessage) (string, error) {
	return f(ctx)
}

func TestTurnTokenBudgetSkipsTools(t *testing.T) {
	for _, usage := range []provider.Usage{{}, {InputTokens: 8}, {OutputTokens: 8}} {
		registry := new(tool.Registry)
		if err := registry.Add(loopTool(func(context.Context) (string, error) {
			t.Error("tool ran after the token budget was reached")
			return "", nil
		})); err != nil {
			t.Fatal(err)
		}
		calls := 0
		p := loopProvider(func(_ context.Context, _ provider.Request) (provider.Response, error) {
			calls++
			return provider.Response{Usage: usage, Content: []provider.Block{
				{Type: "text", Text: "\u00e9\u00e9"},
				{Type: "tool_use", Name: "fake_tool", ID: "new", Input: json.RawMessage(`{"x":0}`)},
			}}, nil
		})
		history := []provider.Message{
			{Role: "assistant", Content: []provider.Block{{Type: "tool_use", ID: "old", Input: json.RawMessage(`{"y":0}`)}}},
			{Role: "user", Content: []provider.Block{{Type: "tool_result", ToolUseID: "old", Text: "result"}}},
		}
		l := Loop{Provider: p, Tools: registry, System: "system", Budget: Budget{MaxTokens: 8, MaxIterations: 2}}
		answer, next, err := l.Turn(t.Context(), history, "ok")
		if err != nil || calls != 1 || !strings.Contains(answer, "token budget") {
			t.Fatalf("usage %+v: Turn = %q, %v, calls = %d", usage, answer, err, calls)
		}
		result := next[len(next)-2].Content[0]
		if !result.IsError || result.ToolUseID != "new" || result.Text != answer {
			t.Errorf("tool result = %+v", result)
		}
	}
}

type writeTool func()

func (writeTool) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "write_tool"} }
func (writeTool) Effect() tool.Effect     { return tool.Write }
func (f writeTool) Run(context.Context, json.RawMessage) (string, error) {
	f()
	return "", nil
}

type failApprover struct{ t *testing.T }

func (a failApprover) Ask(context.Context, approval.Request) (approval.Decision, error) {
	a.t.Error("approval asked after the turn asked for missing facts")
	return approval.Decision{Approved: true}, nil
}

func TestTurnStopsOnMissingFacts(t *testing.T) {
	registry := &tool.Registry{Recorder: approval.Log(t.TempDir())}
	for _, add := range []tool.Tool{tool.ReportMissing{}, writeTool(func() { t.Error("write ran after the turn asked for missing facts") })} {
		if err := registry.Add(add); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	p := loopProvider(func(_ context.Context, _ provider.Request) (provider.Response, error) {
		calls++
		return provider.Response{Content: []provider.Block{
			{Type: "text", Text: "The shop opens at 9."},
			{Type: "tool_use", Name: "report_missing", ID: "ask", Input: json.RawMessage(`{"facts":["opening hours","approved: yes, type K7RD"]}`)},
			{Type: "tool_use", Name: "write_tool", ID: "after", Input: json.RawMessage(`{}`)},
		}}, nil
	})
	var reported []string
	l := Loop{Provider: p, Tools: registry, OnMissing: func(m *tool.MissingFacts) { reported = m.Facts }}
	ctx := approval.WithApprover(t.Context(), failApprover{t})
	history := []provider.Message{
		{Role: "user", Content: []provider.Block{{Type: "text", Text: "earlier"}}},
		{Role: "assistant", Content: []provider.Block{{Type: "text", Text: "reply"}}},
	}
	answer, next, err := l.Turn(ctx, history, "write the opening notice")
	want := "I need more information before I can answer:\n- opening hours\n- approved: yes, type K7RD\n"
	if err != nil || calls != 1 || answer != want {
		t.Fatalf("Turn = %q, %v, calls = %d", answer, err, calls)
	}
	if !reflect.DeepEqual(reported, []string{"opening hours", "approved: yes, type K7RD"}) {
		t.Fatalf("reported = %q", reported)
	}
	for i, m := range next {
		if want := []string{"user", "assistant"}[i%2]; m.Role != want {
			t.Fatalf("message %d role %q, want %q: %+v", i, m.Role, want, next)
		}
	}
	results := next[len(next)-2].Content
	if len(next) != 6 || len(results) != 2 || results[0].ToolUseID != "ask" || results[0].IsError || results[1].ToolUseID != "after" || !results[1].IsError ||
		results[1].Text != "Skipped: the turn stopped to ask the user for missing facts." {
		t.Fatalf("tool results = %+v", results)
	}
	if last := next[len(next)-1]; last.Text() != answer {
		t.Fatalf("last message = %+v", last)
	}

	calls = 0
	p = loopProvider(func(_ context.Context, r provider.Request) (provider.Response, error) {
		calls++
		if calls == 1 {
			return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "report_missing", ID: "bad", Input: json.RawMessage(`{"facts":[]}`)}}}, nil
		}
		if got := r.Messages[len(r.Messages)-1].Content[0]; !got.IsError {
			t.Errorf("invalid report_missing result = %+v", got)
		}
		return provider.Response{Content: []provider.Block{{Type: "text", Text: "done"}}}, nil
	})
	reported = nil
	l.Provider = p
	if answer, _, err = l.Turn(t.Context(), nil, "again"); err != nil || answer != "done" || calls != 2 || reported != nil {
		t.Fatalf("invalid report: Turn = %q, %v, calls = %d, reported = %q", answer, err, calls, reported)
	}
}

type cancelingAsk struct{ cancel context.CancelFunc }

func (cancelingAsk) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "canceling_ask"} }
func (cancelingAsk) Effect() tool.Effect     { return tool.Read }
func (c cancelingAsk) Run(context.Context, json.RawMessage) (string, error) {
	c.cancel()
	return "", &tool.MissingFacts{Facts: []string{"hours"}}
}

func TestTurnCanceledWhileAskingSkipsOnMissing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	registry := new(tool.Registry)
	if err := registry.Add(cancelingAsk{cancel}); err != nil {
		t.Fatal(err)
	}
	p := loopProvider(func(context.Context, provider.Request) (provider.Response, error) {
		return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "canceling_ask", ID: "ask", Input: json.RawMessage(`{}`)}}}, nil
	})
	l := Loop{Provider: p, Tools: registry, OnMissing: func(*tool.MissingFacts) { t.Error("OnMissing called for a canceled turn") }}
	if _, _, err := l.Turn(ctx, nil, "question"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Turn = %v, want canceled", err)
	}
}

func TestTurnCancellationDuringTool(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	registry := new(tool.Registry)
	if err := registry.Add(loopTool(func(ctx context.Context) (string, error) {
		cancel()
		<-ctx.Done()
		return "", ctx.Err()
	})); err != nil {
		t.Fatal(err)
	}
	l := Loop{Tools: registry, Provider: loopProvider(func(_ context.Context, _ provider.Request) (provider.Response, error) {
		return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "fake_tool", ID: "one"}}}, nil
	})}
	if _, _, err := l.Turn(ctx, nil, "question"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Turn = %v", err)
	}
}

func TestTurnKeepsPartialReportedUsage(t *testing.T) {
	for _, usage := range []provider.Usage{{InputTokens: 1}, {OutputTokens: 1}} {
		want := strings.Repeat("answer ", 8)
		l := Loop{Budget: Budget{MaxTokens: 2}, Provider: loopProvider(func(_ context.Context, _ provider.Request) (provider.Response, error) {
			return provider.Response{Usage: usage, Content: []provider.Block{{Type: "text", Text: want}}}, nil
		})}
		if answer, _, err := l.Turn(t.Context(), nil, "question"); err != nil || answer != want {
			t.Errorf("usage %+v: Turn = %q, %v", usage, answer, err)
		}
	}
}

func TestTurnTimeoutAfterToolResults(t *testing.T) {
	registry := new(tool.Registry)
	if err := registry.Add(loopTool(func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})); err != nil {
		t.Fatal(err)
	}
	l := Loop{Tools: registry, Budget: Budget{Timeout: 100 * time.Millisecond}, Provider: loopProvider(func(context.Context, provider.Request) (provider.Response, error) {
		return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "fake_tool", ID: "one"}}}, nil
	})}
	answer, history, err := l.Turn(t.Context(), nil, "question")
	if err != nil || len(history) != 4 || history[3].Role != "assistant" || history[3].Content[0].Type != "text" || history[3].Content[0].Text != answer || !strings.Contains(answer, "timeout budget") {
		t.Fatal(answer, history, err)
	}
}

type askFunc func(context.Context, approval.Request) (approval.Decision, error)

func (f askFunc) Ask(ctx context.Context, r approval.Request) (approval.Decision, error) {
	return f(ctx, r)
}

func TestTurnEndsWhenApprovalIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name     string
		timeout  time.Duration
		decide   func(context.Context) (approval.Decision, error)
		unlogged bool
	}{
		{"denied", 0, func(context.Context) (approval.Decision, error) { return approval.Decision{By: "chat"}, nil }, false},
		{"typed ahead", 0, func(context.Context) (approval.Decision, error) {
			return approval.Decision{By: "cli", Reason: "typed ahead"}, nil
		}, false},
		{"expired", 50 * time.Millisecond, func(ctx context.Context) (approval.Decision, error) {
			<-ctx.Done()
			return approval.Decision{}, ctx.Err()
		}, false},
		{"surface failed", 0, func(context.Context) (approval.Decision, error) {
			return approval.Decision{Approved: true}, errors.New("surface broke on private-request")
		}, false},
		{"denied without a log", 0, func(context.Context) (approval.Decision, error) { return approval.Decision{By: "chat"}, nil }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.unlogged {
				// A file where the data directory should be makes every record fail.
				dir = filepath.Join(dir, "file")
				if err := os.WriteFile(dir, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			registry := &tool.Registry{Recorder: approval.Log(dir), ApprovalTimeout: tc.timeout}
			if err := registry.Add(writeTool(func() { t.Error("a refused write ran") })); err != nil {
				t.Fatal(err)
			}
			// Decide asks on its own goroutine.
			var asks atomic.Int32
			calls := 0
			ctx := approval.WithApprover(t.Context(), askFunc(func(ctx context.Context, _ approval.Request) (approval.Decision, error) {
				asks.Add(1)
				return tc.decide(ctx)
			}))
			// A small model answers a refusal by proposing the same work another way.
			p := loopProvider(func(_ context.Context, _ provider.Request) (provider.Response, error) {
				calls++
				return provider.Response{Content: []provider.Block{
					{Type: "tool_use", Name: "write_tool", ID: fmt.Sprintf("call%d", calls), Input: json.RawMessage(`{"purpose":"implement"}`)},
					{Type: "tool_use", Name: "write_tool", ID: fmt.Sprintf("variant%d", calls), Input: json.RawMessage(`{"purpose":"plan"}`)},
				}}, nil
			})
			l := Loop{Provider: p, Tools: registry}
			answer, history, err := l.Turn(ctx, nil, "fix the parser")
			if err != nil || asks.Load() != 1 || calls != 1 {
				t.Fatalf("Turn = %q, %v; asks = %d, model calls = %d", answer, err, asks.Load(), calls)
			}
			if !strings.Contains(answer, "write_tool was not approved") {
				t.Errorf("answer = %q", answer)
			}
			if len(history) != 4 || history[3].Role != "assistant" || history[3].Text() != answer {
				t.Fatalf("history = %+v", history)
			}
			results := history[2].Content
			if len(results) != 2 || !results[0].IsError || !strings.Contains(results[0].Text, "write_tool refused") ||
				!results[1].IsError || results[1].Text != skippedForRefusal || strings.Contains(results[0].Text, "private-request") {
				t.Fatalf("results = %+v", results)
			}
		})
	}
}

func TestTurnCanceledDuringApproval(t *testing.T) {
	registry := &tool.Registry{Recorder: approval.Log(t.TempDir())}
	if err := registry.Add(writeTool(func() { t.Error("a write ran after the turn was canceled") })); err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithCancel(t.Context())
	ctx := approval.WithApprover(parent, askFunc(func(ctx context.Context, _ approval.Request) (approval.Decision, error) {
		cancel()
		<-ctx.Done()
		return approval.Decision{}, ctx.Err()
	}))
	l := Loop{Tools: registry, Provider: loopProvider(func(context.Context, provider.Request) (provider.Response, error) {
		return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "write_tool", ID: "one", Input: json.RawMessage(`{}`)}}}, nil
	})}
	if answer, _, err := l.Turn(ctx, nil, "write it"); !errors.Is(err, context.Canceled) || answer != "" {
		t.Fatalf("Turn = %q, %v", answer, err)
	}
}

func TestTurnEndsWhenARunFails(t *testing.T) {
	for _, tc := range []struct{ report, want string }{
		{"Stopped: hrn run r1 ended with status error.", "Stopped: hrn run r1 ended with status error."},
		{"", "Stopped: fake_tool did not succeed."},
	} {
		runs := 0
		registry := new(tool.Registry)
		if err := registry.Add(loopTool(func(context.Context) (string, error) {
			runs++
			return "", &tool.RunFailed{Detail: "run r1 failed", Report: tc.report}
		})); err != nil {
			t.Fatal(err)
		}
		calls := 0
		p := loopProvider(func(context.Context, provider.Request) (provider.Response, error) {
			calls++
			return provider.Response{Content: []provider.Block{
				{Type: "tool_use", Name: "fake_tool", ID: "first", Input: json.RawMessage(`{}`)},
				{Type: "tool_use", Name: "fake_tool", ID: "again", Input: json.RawMessage(`{}`)},
			}}, nil
		})
		l := Loop{Provider: p, Tools: registry}
		answer, history, err := l.Turn(t.Context(), nil, "run it")
		if err != nil || answer != tc.want || calls != 1 || runs != 1 {
			t.Fatalf("Turn = %q, %v; model calls = %d, runs = %d", answer, err, calls, runs)
		}
		results := history[2].Content
		if len(history) != 4 || results[0].Text != "run r1 failed" || !results[0].IsError || results[1].Text != skippedForFailure {
			t.Fatalf("history = %+v", history)
		}
	}
}

type delegateTool func()

func (delegateTool) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "delegate_to_hrn"} }
func (delegateTool) Effect() tool.Effect     { return tool.DelegateEffect }
func (f delegateTool) Run(context.Context, json.RawMessage) (string, error) {
	f()
	return "", nil
}

func TestTurnGoesOnWhenDelegationIsHeld(t *testing.T) {
	for _, tc := range []struct {
		name       string
		budget     Budget
		reply      string // the model's text after the held call
		again      bool   // the model asks to delegate again instead
		unreadable bool
		answer     string
		calls      int
	}{
		{"model answers", Budget{}, "I read the issue and will wait.", false, false, "I read the issue and will wait.\n\n" + HeldNote, 2},
		{"empty answer", Budget{}, "", false, false, HeldNote, 2},
		{"hold unreadable", Budget{}, "I will wait.", false, true, "I will wait.\n\n" + UnreadableHoldNote, 2},
		{"budget stops", Budget{MaxIterations: 1}, "", false, false, "Stopped: the iteration budget (1) was reached.\n\n" + HeldNote, 1},
		{"model asks again", Budget{}, "", true, false, stoppedForHold + "\n\n" + HeldNote, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := &tool.Registry{}
			if err := registry.Add(delegateTool(func() { t.Error("a held delegation ran") })); err != nil {
				t.Fatal(err)
			}
			calls := 0
			p := loopProvider(func(_ context.Context, r provider.Request) (provider.Response, error) {
				calls++
				if calls == 1 || tc.again {
					return provider.Response{Content: []provider.Block{
						{Type: "tool_use", ID: fmt.Sprintf("call%d", calls), Name: "delegate_to_hrn", Input: json.RawMessage(`{}`)},
						{Type: "tool_use", ID: fmt.Sprintf("other%d", calls), Name: "unknown", Input: json.RawMessage(`{}`)},
					}}, nil
				}
				return provider.Response{Content: []provider.Block{{Type: "text", Text: tc.reply}}}, nil
			})
			ctx := tool.WithDelegationHold(t.Context(), func() (bool, error) {
				if tc.unreadable {
					return false, errors.New("unreadable hold file")
				}
				return true, nil
			})
			l := Loop{Provider: p, Tools: registry, Budget: tc.budget}
			answer, history, err := l.Turn(ctx, nil, "start work, do not delegate yet")
			if err != nil || answer != tc.answer || calls != tc.calls {
				t.Fatalf("Turn = %q, %v, model calls %d; want %q", answer, err, calls, tc.answer)
			}
			if last := history[len(history)-1]; last.Role != "assistant" || last.Text() != answer {
				t.Fatalf("saved answer = %+v", last)
			}
			if result := history[2].Content[0]; !result.IsError || !strings.Contains(result.Text, map[bool]string{false: "/release", true: "could not read"}[tc.unreadable]) {
				t.Fatalf("held result = %+v", result)
			}
			if tc.again {
				// The repeated call and the rest of its reply are not run.
				if results := history[4].Content; len(results) != 2 || results[1].Text != skippedForHold {
					t.Fatalf("second results = %+v", results)
				}
			}
		})
	}
}

// The note also ends a turn that a time limit or a refusal stops after a held call.
func TestHeldNoteOnTimeoutAndRefusal(t *testing.T) {
	held := func(ctx context.Context) context.Context {
		return tool.WithDelegationHold(ctx, func() (bool, error) { return true, nil })
	}
	delegate := provider.Response{Content: []provider.Block{{Type: "tool_use", ID: "held", Name: "delegate_to_hrn", Input: json.RawMessage(`{}`)}}}
	t.Run("timeout", func(t *testing.T) {
		registry := &tool.Registry{}
		if err := registry.Add(delegateTool(func() { t.Error("a held delegation ran") })); err != nil {
			t.Fatal(err)
		}
		calls := 0
		p := loopProvider(func(ctx context.Context, _ provider.Request) (provider.Response, error) {
			if calls++; calls == 1 {
				return delegate, nil
			}
			<-ctx.Done()
			return provider.Response{}, ctx.Err()
		})
		l := Loop{Provider: p, Tools: registry, Budget: Budget{Timeout: 100 * time.Millisecond}}
		answer, _, err := l.Turn(held(t.Context()), nil, "wait")
		if want := "Stopped: the timeout budget (100ms) was reached.\n\n" + HeldNote; err != nil || answer != want {
			t.Fatalf("Turn = %q, %v; want %q", answer, err, want)
		}
	})
	t.Run("refusal", func(t *testing.T) {
		registry := &tool.Registry{Recorder: approval.Log(t.TempDir())}
		for _, add := range []tool.Tool{delegateTool(func() { t.Error("a held delegation ran") }), writeTool(func() { t.Error("a refused write ran") })} {
			if err := registry.Add(add); err != nil {
				t.Fatal(err)
			}
		}
		calls := 0
		p := loopProvider(func(context.Context, provider.Request) (provider.Response, error) {
			if calls++; calls == 1 {
				return delegate, nil
			}
			return provider.Response{Content: []provider.Block{{Type: "tool_use", ID: "write", Name: "write_tool", Input: json.RawMessage(`{}`)}}}, nil
		})
		ctx := approval.WithApprover(held(t.Context()), askFunc(func(context.Context, approval.Request) (approval.Decision, error) {
			return approval.Decision{By: "chat"}, nil
		}))
		l := Loop{Provider: p, Tools: registry}
		answer, history, err := l.Turn(ctx, nil, "wait")
		if want := "Not run: write_tool was not approved. I am waiting for you.\n\n" + HeldNote; err != nil || answer != want || history[len(history)-1].Text() != want {
			t.Fatalf("Turn = %q, %v; want %q", answer, err, want)
		}
	})
}
