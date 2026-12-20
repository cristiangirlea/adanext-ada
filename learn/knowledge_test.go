package learn

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/memory"
)

// A sweep during a back-off names the next attempt once, and again only when the time changes.
func TestKnowledgeBackoffReportedOncePerTime(t *testing.T) {
	dir := t.TempDir()
	m, err := memory.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := os.MkdirAll(filepath.Join(dir, "learning"), 0700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	review := KnowledgeReview{
		Scope:   hrnexec.KnowledgeScope{TenantID: "t", ProjectID: "p", Backend: "b", Model: "m", Revision: "r"},
		Backend: "claude",
	}.WithDiagnostics(func(line string) { lines = append(lines, line) })
	first := time.Now().UTC().Add(time.Hour)
	for i, next := range []time.Time{first, first, first.Add(time.Hour), first.Add(time.Hour)} {
		state := fmt.Sprintf(`{"proposals":[],"reviewed":{},"knowledge_backoff":{"failures":1,"next":%q}}`, next.Format(time.RFC3339Nano))
		if err := os.WriteFile(filepath.Join(dir, "learning", "owner.json"), []byte(state), 0600); err != nil {
			t.Fatal(err)
		}
		if items, err := ProposeKnowledge(t.Context(), Store{Memory: m}, "owner", review); err != nil || len(items) != 0 {
			t.Fatal(items, err)
		}
		if want := i/2 + 1; len(lines) != want || !strings.HasSuffix(lines[want-1], next.Format(time.RFC3339Nano)) {
			t.Fatalf("sweep %d: diagnostics = %q, want %d", i, lines, want)
		}
	}
}
