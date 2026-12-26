package tool_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

// redelegatingProvider answers every tool result by delegating the same task
// again, as a small local model did after a run hit its token limit.
type redelegatingProvider struct {
	input json.RawMessage
	calls *int
}

func (redelegatingProvider) Name() string { return "fake" }
func (p redelegatingProvider) Complete(context.Context, provider.Request) (provider.Response, error) {
	*p.calls++
	if *p.calls > 3 {
		return provider.Response{Content: []provider.Block{{Type: "text", Text: "gave up"}}}, nil
	}
	return provider.Response{Content: []provider.Block{
		{Type: "tool_use", Name: "delegate_to_hrn", ID: "again", Input: p.input},
		{Type: "tool_use", Name: "delegate_to_hrn", ID: "variant", Input: p.input},
	}}, nil
}

// startedRuns counts the fake hrn processes that started.
func startedRuns(t *testing.T, marker string) int {
	t.Helper()
	data, err := os.ReadFile(marker)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

func TestGateStopEndsApprovedRetries(t *testing.T) {
	const stop = "gate: stopped: command outside the gate"
	const event = `[{"kind":"error","text":"gate: stopped: command outside the gate"}]`
	for _, tc := range []struct {
		name, resultError, events, stream, warning string
	}{
		{"result", stop, "", "", "may have run outside the gate"},
		{"event", "", event, "", "may have run outside the gate"},
		{"event then EOF", "", event, "eof", "may have run outside the gate"},
		{"result then malformed frame", stop, "", "trailing", "may have run outside the gate"},
		{"accepted then truncated", "", "", "truncated", "outcome is unknown"},
		{"written without acknowledgement", "", "", "unacknowledged", "outcome is unknown"},
		{"wrong rejection", "", "", "mismatch", "outcome is unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(t.TempDir(), "started")
			t.Setenv("HRN_TEST_DELEGATE", "auto")
			t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
			t.Setenv("HRN_TEST_DELEGATE_STREAM", tc.stream)
			t.Setenv("HRN_TEST_DELEGATE_ERROR", tc.resultError)
			t.Setenv("HRN_TEST_DELEGATE_CUSTOM_EVENTS", tc.events)
			t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
			r, ctx, asked := retryRegistry(t, "auto", root, true)
			calls := 0
			l := loop.Loop{Provider: redelegatingProvider{retryInput(root, 2), &calls}, Tools: r}
			answer, history, err := l.Turn(ctx, nil, "Delegate and retry twice")
			if err != nil || len(*asked) != 1 || calls != 1 || startedRuns(t, marker) != 1 {
				t.Fatalf("Turn = %q, %v, approvals = %d, model calls = %d, starts = %d", answer, err, len(*asked), calls, startedRuns(t, marker))
			}
			if !strings.Contains(answer, tc.warning) || strings.Contains(answer, "try again") ||
				!strings.Contains(answer, "Check the workspace") || len(history) != 4 || len(history[2].Content) != 2 ||
				!strings.Contains(history[2].Content[1].Text, "Skipped") ||
				!strings.Contains(history[2].Content[0].Text, tc.warning) {
				t.Fatalf("unsafe or missing stop report: %q, history = %+v", answer, history)
			}
		})
	}
}

func TestKnownFailuresStillRetry(t *testing.T) {
	for _, mode := range []string{"1", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(t.TempDir(), "started")
			t.Setenv("HRN_TEST_DELEGATE", mode)
			t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
			t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
			// A quoted marker in an ordinary failure or in model output is not a gate stop.
			t.Setenv("HRN_TEST_DELEGATE_ERROR", "example: gate: stopped: quoted")
			t.Setenv("HRN_TEST_DELEGATE_CUSTOM_EVENTS", `[{"kind":"text","text":"gate: stopped: quoted"}]`)
			r, ctx, asked := retryRegistry(t, "readonly", root, true)
			_, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 1))
			if err == nil || len(*asked) != 1 || startedRuns(t, marker) != 2 {
				t.Fatalf("Run = %v, approvals = %d, starts = %d", err, len(*asked), startedRuns(t, marker))
			}
		})
	}
}

func TestFailedDelegationEndsTheTurn(t *testing.T) {
	for _, tc := range []struct {
		name, mode, status, events string
		want                       []string
	}{
		{"error", "1", "error", `[{"kind":"error","text":"response hit max_tokens"}]`,
			[]string{"hrn run succeeded-run ended with status error", "It reported: response hit max_tokens", "Its answer: readonly code analysis"}},
		{"timeout", "1", "timeout", "", []string{"hrn run succeeded-run ended with status timeout"}},
		{"rejected", "rejected", "", "", []string{"hrn could not run the task", "denied"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(t.TempDir(), "started")
			t.Setenv("HRN_TEST_DELEGATE", tc.mode)
			t.Setenv("HRN_TEST_DELEGATE_STATUS", tc.status)
			t.Setenv("HRN_TEST_DELEGATE_CUSTOM_EVENTS", tc.events)
			t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
			r := new(tool.Registry)
			if err := r.Add(tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured"}); err != nil {
				t.Fatal(err)
			}
			input, _ := json.Marshal(map[string]string{"prompt": "change the code", "dir": root, "purpose": "implement"})
			calls := 0
			l := loop.Loop{Provider: redelegatingProvider{input, &calls}, Tools: r}
			answer, history, err := l.Turn(t.Context(), nil, "Delegate it, then tell me what the run reported")
			if err != nil || calls != 1 || startedRuns(t, marker) != 1 {
				t.Fatalf("Turn = %q, %v; model calls = %d, runs started = %d", answer, err, calls, startedRuns(t, marker))
			}
			for _, want := range append(tc.want, "did not start it again") {
				if !strings.Contains(answer, want) {
					t.Errorf("answer lacks %q:\n%s", want, answer)
				}
			}
			if len(history) != 4 || history[3].Role != "assistant" || history[3].Text() != answer {
				t.Fatalf("history = %+v", history)
			}
			results := history[2].Content
			if len(results) != 2 || !results[0].IsError || !results[1].IsError || !strings.Contains(results[1].Text, "Skipped") {
				t.Fatalf("results = %+v", results)
			}
			// The model's result keeps the full detail for the next turn.
			if want := map[bool]string{true: "The run's answer:\nreadonly code analysis", false: "delegate to hrn: hrn rejected the task"}[tc.status != ""]; !strings.Contains(results[0].Text, want) {
				t.Errorf("tool result lacks %q:\n%s", want, results[0].Text)
			}
		})
	}
}
