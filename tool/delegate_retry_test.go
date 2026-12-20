package tool_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/tool"
)

// retryRegistry runs delegate_to_hrn with every approval request answered by approve.
func retryRegistry(t *testing.T, mode, root string, approve bool) (*tool.Registry, context.Context, *[]string) {
	t.Helper()
	r := &tool.Registry{Recorder: approval.Log(t.TempDir())}
	if err := r.Add(tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: mode, Backend: "configured"}); err != nil {
		t.Fatal(err)
	}
	var asked []string
	ctx := approval.WithApprover(t.Context(), askFunc(func(_ context.Context, req approval.Request) (approval.Decision, error) {
		asked = append(asked, req.Summary)
		return approval.Decision{Approved: approve, By: "test"}, nil
	}))
	return r, ctx, &asked
}

func retryInput(root string, retries int) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"prompt": "change the code", "dir": root, "purpose": "implement", "retries": retries})
	return raw
}

// Retries the user approved start nothing while isolation is on.
func TestApprovedRetriesStartNothingWhenIsolated(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv("HRN_TEST_DELEGATE", "1")
	t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
	t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
	r := &tool.Registry{Recorder: approval.Log(t.TempDir())}
	if err := r.Add(tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured",
		Isolation: isolation.Settings{Mode: isolation.Container, Image: "ada-test-image", Gate: filepath.Join(root, "gate")}}); err != nil {
		t.Fatal(err)
	}
	asked := 0
	ctx := approval.WithApprover(t.Context(), askFunc(func(context.Context, approval.Request) (approval.Decision, error) {
		asked++
		return approval.Decision{Approved: true, By: "test"}, nil
	}))
	_, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 2))
	if asked != 1 || err == nil || !strings.Contains(err.Error(), "isolation.mode is container") {
		t.Fatalf("approvals %d, Run = %v", asked, err)
	}
	if got := startedRuns(t, marker); got != 0 {
		t.Fatalf("runs started while isolated = %d", got)
	}
}

func TestDelegationRetriesOnlyWhenAsked(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		retries    int
		okAfter    string
		runs       int
		want       []string
		failed     bool
	}{
		{"retries used up", "readonly", 2, "", 3, []string{"did not succeed in any of the 3 attempts", "- hrn run succeeded-run ended with status error"}, true},
		{"second attempt succeeds", "readonly", 1, "1", 2, []string{"Earlier attempts that did not succeed:\n- hrn run succeeded-run ended with status error", "Status: ok"}, false},
		{"auto mode", "auto", 1, "", 2, []string{"did not succeed in any of the 2 attempts"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(t.TempDir(), "started")
			t.Setenv("HRN_TEST_DELEGATE", map[string]string{"readonly": "1", "auto": "auto"}[tc.mode])
			t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
			t.Setenv("HRN_TEST_DELEGATE_OK_AFTER", tc.okAfter)
			t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
			r, ctx, asked := retryRegistry(t, tc.mode, root, true)
			text, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, tc.retries))
			if len(*asked) != 1 || !strings.HasSuffix((*asked)[0], fmt.Sprintf(" retries=%d", tc.retries)) {
				t.Fatalf("approval requests = %q", *asked)
			}
			if tc.failed {
				var failed *tool.RunFailed
				if !errors.As(err, &failed) {
					t.Fatalf("Run = %q, %v; want a failed run", text, err)
				}
				text = failed.Report
				// The model keeps every attempt's detail.
				if got := strings.Count(failed.Detail, "The run's answer:\nreadonly code analysis"); got != tc.runs {
					t.Errorf("detail has %d attempts, want %d:\n%s", got, tc.runs, failed.Detail)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got := startedRuns(t, marker); got != tc.runs {
				t.Errorf("runs started = %d, want %d", got, tc.runs)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("result lacks %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestDelegationRetriesNeedApproval(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv("HRN_TEST_DELEGATE", "1")
	t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
	t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
	// A readonly delegation with retries asks, and a denial runs nothing.
	r, ctx, asked := retryRegistry(t, "readonly", root, false)
	if _, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 2)); !errors.Is(err, tool.ErrRefused) || len(*asked) != 1 {
		t.Fatalf("Run = %v, asked %q", err, *asked)
	}
	// Without a way to ask, retries are refused.
	if _, err := r.Run(t.Context(), "delegate_to_hrn", retryInput(root, 1)); !errors.Is(err, tool.ErrNoApprover) {
		t.Fatalf("Run without an approver = %v", err)
	}
	// Called directly, without the approved summary, it refuses too.
	d := tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured"}
	if _, err := d.Run(t.Context(), retryInput(root, 1)); err == nil || !strings.Contains(err.Error(), "retries require approval") {
		t.Fatalf("Run = %v", err)
	}
	if got := startedRuns(t, marker); got != 0 {
		t.Fatalf("runs started = %d", got)
	}
	// Without retries a readonly delegation still runs without asking.
	if _, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 0)); !errors.As(err, new(*tool.RunFailed)) || len(*asked) != 1 {
		t.Fatalf("Run = %v, asked %q", err, *asked)
	}
	for _, retries := range []string{"3", "-1", "1.5", `"1"`} {
		input := json.RawMessage(`{"prompt":"p","dir":` + mustJSON(root) + `,"retries":` + retries + `}`)
		if _, err := d.Run(t.Context(), input); err == nil || !strings.Contains(err.Error(), "retries") {
			t.Errorf("retries %s: Run = %v", retries, err)
		}
	}
	plain, _ := json.Marshal(map[string]string{"prompt": "p", "dir": root})
	if summary, err := d.Summary(plain); err != nil || strings.Contains(summary, "retries") {
		t.Errorf("Summary without retries = %q, %v", summary, err)
	}
}

func TestDelegationCanceledDuringARetry(t *testing.T) {
	for _, tc := range []struct {
		name, hangAfter string
		runs            int
		earlier         bool
	}{
		{"first attempt", "0", 1, false},
		{"second attempt", "1", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(t.TempDir(), "started")
			t.Setenv("HRN_TEST_DELEGATE", "1")
			t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
			t.Setenv("HRN_TEST_DELEGATE_HANG_AFTER", tc.hangAfter)
			t.Setenv("HRN_TEST_DELEGATE_STARTED", marker)
			r, ctx, _ := retryRegistry(t, "readonly", root, true)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			// The hanging run's first tool call is the cue to cancel the turn.
			ctx = tool.WithProgress(ctx, func(p tool.Progress) {
				if strings.HasSuffix(p.Text, ": sleep") {
					cancel()
				}
			})
			_, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 2))
			if !errors.Is(err, context.Canceled) || errors.As(err, new(*tool.RunFailed)) {
				t.Fatalf("Run = %v; want a cancellation", err)
			}
			if got := strings.Contains(err.Error(), "Earlier attempts that did not succeed:\nhrn run succeeded-run ended with status error"); got != tc.earlier {
				t.Errorf("error keeps the earlier attempt = %t:\n%v", got, err)
			}
			if got := startedRuns(t, marker); got != tc.runs {
				t.Errorf("runs started = %d, want %d", got, tc.runs)
			}
		})
	}
}

func TestFailedRunReportIsCleaned(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ADA_TEST_DELEGATE_TOKEN", "report-token-value-1234")
	t.Setenv("HRN_TEST_DELEGATE", "1")
	t.Setenv("HRN_TEST_DELEGATE_STATUS", "error")
	events, _ := json.Marshal([]map[string]any{{"kind": "error", "text": "push failed: token=abc123secret at " + filepath.Join(home, "repo") + "\nsecond line"}})
	t.Setenv("HRN_TEST_DELEGATE_CUSTOM_EVENTS", string(events))
	t.Setenv("HRN_TEST_DELEGATE_FINAL", "used report-token-value-1234\n"+strings.Repeat("long answer ", 200))
	d := tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured"}
	input, _ := json.Marshal(map[string]string{"prompt": "change the code", "dir": root, "purpose": "implement"})
	_, err := d.Run(t.Context(), input)
	var failed *tool.RunFailed
	if !errors.As(err, &failed) {
		t.Fatalf("Run = %v", err)
	}
	for _, absent := range []string{"report-token-value-1234", "abc123secret", home} {
		if strings.Contains(failed.Report, absent) {
			t.Errorf("report contains %q:\n%s", absent, failed.Report)
		}
	}
	lines := strings.Split(failed.Report, "\n")
	if len(lines) != 3 || !strings.Contains(lines[1], "It reported: push failed: token=[redacted] at "+filepath.Join("~", "repo")+" second line.") {
		t.Fatalf("report = %q", failed.Report)
	}
	// The 2,400-byte answer is cut to 500 bytes.
	_, answer, _ := strings.Cut(lines[1], "Its answer: ")
	if !strings.HasPrefix(answer, "used [redacted] long answer") || len(answer) > 500 || !strings.HasSuffix(answer, "...") {
		t.Fatalf("answer in the report (%d bytes) = %q", len(answer), answer)
	}
	// The model's result keeps the detail for the next turn.
	for _, want := range []string{"hrn run succeeded-run ended with status error.", "Errors the run reported:\n- push failed", "The run's answer:\nused"} {
		if !strings.Contains(failed.Detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, failed.Detail)
		}
	}
}

func mustJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}
