package tool_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/tool"
)

// A hold set after the call was classified still keeps hrn from starting:
// between attempts of an approved retry, and while the call waits for approval.
func TestHoldStopsApprovedDelegations(t *testing.T) {
	t.Run("between retries", func(t *testing.T) {
		root := t.TempDir()
		marker := filepath.Join(t.TempDir(), "started")
		t.Setenv("ADA_TEST_DELEGATE", "1")
		t.Setenv("ADA_TEST_DELEGATE_STATUS", "error")
		t.Setenv("ADA_TEST_DELEGATE_STARTED", marker)
		r, ctx, asked := retryRegistry(t, "readonly", root, true)
		// The person sends /hold once the first attempt has started.
		ctx = tool.WithDelegationHold(ctx, func() (bool, error) { return startedRuns(t, marker) > 0, nil })
		_, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 2))
		var failed *tool.RunFailed
		if !errors.As(err, &failed) || len(*asked) != 1 {
			t.Fatalf("Run = %v; approvals %q", err, *asked)
		}
		if got := startedRuns(t, marker); got != 1 {
			t.Fatalf("runs started = %d, want 1", got)
		}
		for _, want := range []string{"did not start it again because delegation is on hold", "- hrn run succeeded-run ended with status error", "Send /release"} {
			if !strings.Contains(failed.Report, want) {
				t.Errorf("report lacks %q:\n%s", want, failed.Report)
			}
		}
		if !strings.Contains(failed.Detail, "Not started again: delegate_to_hrn not run") {
			t.Errorf("detail = %s", failed.Detail)
		}
	})
	t.Run("unreadable between retries", func(t *testing.T) {
		root := t.TempDir()
		marker := filepath.Join(t.TempDir(), "started")
		t.Setenv("ADA_TEST_DELEGATE", "1")
		t.Setenv("ADA_TEST_DELEGATE_STATUS", "error")
		t.Setenv("ADA_TEST_DELEGATE_STARTED", marker)
		r, ctx, _ := retryRegistry(t, "readonly", root, true)
		ctx = tool.WithDelegationHold(ctx, func() (bool, error) {
			if startedRuns(t, marker) > 0 {
				return false, errors.New("hold file unreadable")
			}
			return false, nil
		})
		_, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 2))
		var failed *tool.RunFailed
		if !errors.As(err, &failed) || startedRuns(t, marker) != 1 {
			t.Fatalf("Run = %v; runs = %d", err, startedRuns(t, marker))
		}
		// /release cannot lift a hold Ada cannot read, so the report must not offer it.
		if !strings.Contains(failed.Report, "could not read the delegation hold") || strings.Contains(failed.Report, "/release") {
			t.Fatalf("report = %s", failed.Report)
		}
	})
	t.Run("during approval", func(t *testing.T) {
		root := t.TempDir()
		marker := filepath.Join(t.TempDir(), "started")
		t.Setenv("ADA_TEST_DELEGATE", "auto")
		t.Setenv("ADA_TEST_DELEGATE_STARTED", marker)
		r, _, _ := retryRegistry(t, "auto", root, true)
		held := false
		asks := 0
		ctx := approval.WithApprover(t.Context(), askFunc(func(context.Context, approval.Request) (approval.Decision, error) {
			asks++
			held = true // /hold arrives, then the person presses Approve
			return approval.Decision{Approved: true, By: "test"}, nil
		}))
		ctx = tool.WithDelegationHold(ctx, func() (bool, error) { return held, nil })
		_, err := r.Run(ctx, "delegate_to_hrn", retryInput(root, 0))
		if !errors.Is(err, tool.ErrHeld) || asks != 1 || startedRuns(t, marker) != 0 {
			t.Fatalf("Run = %v; asks = %d, runs = %d", err, asks, startedRuns(t, marker))
		}
	})
}
