package channel

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/tool"
	p "github.com/cristiangirlea/harness/contracts/pluginproto"
)

func TestProgressMessagesCoalesce(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	var sent []string
	m := progressMessages{send: func(text string) { sent = append(sent, text) }, now: func() time.Time { return now }}
	m.report(tool.Progress{Text: "hrn run first started", Start: true})
	if len(sent) != 1 || sent[0] != "hrn run first started" {
		t.Fatalf("start = %q", sent)
	}
	for i := range 40 {
		now = now.Add(20 * time.Second)
		m.report(tool.Progress{Text: fmt.Sprintf("hrn shell: step %d", i)})
	}
	m.report(tool.Progress{Text: "hrn run first ended: ok", End: true})
	if len(sent) != 1+progressUpdates+1 {
		t.Fatalf("messages = %d: %q", len(sent), sent)
	}
	if !strings.HasPrefix(sent[1], "hrn shell: step 0\n") || !strings.HasSuffix(sent[1], "hrn shell: step 2") {
		t.Errorf("first update = %q", sent[1])
	}
	last := sent[len(sent)-1]
	if !strings.HasPrefix(last, "(") || !strings.Contains(last, "earlier steps not shown") || !strings.HasSuffix(last, "hrn shell: step 39\nhrn run first ended: ok") ||
		strings.Count(last, "\n") != progressShown {
		t.Errorf("last message = %q", last)
	}

	// A second run in the same turn starts its own budget.
	sent = nil
	m.report(tool.Progress{Text: "hrn run second started", Start: true})
	m.report(tool.Progress{Text: "hrn shell: quick"})
	m.report(tool.Progress{Text: "hrn run second ended: ok", End: true})
	if len(sent) != 2 || sent[1] != "hrn shell: quick\nhrn run second ended: ok" {
		t.Fatalf("second run = %q", sent)
	}
}

func TestProgressMessageCountsHiddenSteps(t *testing.T) {
	for hidden, want := range map[int]string{1: "(1 earlier step not shown)\n", 2: "(2 earlier steps not shown)\n"} {
		var sent []string
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m := progressMessages{send: func(text string) { sent = append(sent, text) }, now: func() time.Time { return now }}
		m.report(tool.Progress{Text: "hrn run first started", Start: true})
		for i := range progressShown - 1 + hidden {
			m.report(tool.Progress{Text: fmt.Sprintf("hrn shell: step %d", i)})
		}
		m.report(tool.Progress{Text: "hrn run first ended: ok", End: true})
		if len(sent) != 2 || !strings.HasPrefix(sent[1], want) {
			t.Errorf("%d hidden: messages = %q", hidden, sent)
		}
	}
}

func TestProgressMessageWriteErrorIsReported(t *testing.T) {
	var status []string
	h := &Host{Settings: Settings{Name: "echo"}, ledger: &ledger{writeErr: errors.New("disk full")}, service: &Service{Status: func(s string) { status = append(status, s) }}}
	h.progress(&p.Inbound{ID: "request", Chat: p.Chat{ID: "chat"}}).report(tool.Progress{Text: "hrn run first started", Start: true})
	if len(status) != 1 || !strings.Contains(status[0], "progress message: disk full") {
		t.Fatalf("status = %q", status)
	}
}
