package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/provider"
)

func TestRepeatLookupAllocations(t *testing.T) {
	s, dir := testStore(t)
	for range 10 {
		if _, err := s.NewSession("owner", "cli", "local", "owner"); err != nil {
			t.Fatal(err)
		}
	}
	active, err := s.Open("owner", "cli", "local", "owner", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(active.ID, "cli", "local", "owner", toolTurns(400)...); err != nil {
		t.Fatal(err)
	}
	reader, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	// Compare with full reads on this platform, independent of timing and
	// the allocator's exact cost for each open or JSON decode.
	full := testing.AllocsPerRun(3, func() {
		if _, err := reader.List("owner", 0); err != nil {
			t.Fatal(err)
		}
	})
	reopen := testing.AllocsPerRun(3, func() {
		if _, err := s.Open("owner", "cli", "local", "owner", 0); err != nil {
			t.Fatal(err)
		}
	})
	if reopen >= full {
		t.Errorf("reopen %.0f allocations, full list %.0f", reopen, full)
	}
	history := func(store *Store) float64 {
		return testing.AllocsPerRun(3, func() {
			if _, err := store.History(active.ID, 40); err != nil {
				t.Fatal(err)
			}
		})
	}
	if warm, cold := history(s), history(reader); warm >= cold/2 {
		t.Errorf("recent history %.0f allocations, full scan %.0f", warm, cold)
	}
}

func rewriteSameSize(t *testing.T, path string, edit func([]byte)) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edit(data)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func TestReopenChecksEverySession(t *testing.T) {
	s, dir := testStore(t)
	open := func(user string) Session {
		t.Helper()
		got, err := s.Open(user, "cli", "local", "sender", 0)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	owner, other := open("owner"), open("other")
	job, err := s.OpenScheduled("owner", "daily")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got := open("owner")
		if got.ID != owner.ID || got.Origins[0].Sender != "sender" {
			t.Fatal(got)
		}
		got.Origins[0].Sender = "changed"
		if got := open("other"); got.ID != other.ID {
			t.Fatal(got)
		}
		if got, err := s.OpenScheduled("owner", "daily"); err != nil || got.ID != job.ID {
			t.Fatal(got, err)
		}
	}
	private := owner.Origins[0]
	private.Private = true
	if got, err := s.OpenAt("owner", private, 0); err != nil || !got.Origins[0].Private {
		t.Fatal(got, err)
	}
	if got := open("owner"); got.Origins[0].Private || !got.Origins[0].FirstSeen.Equal(private.FirstSeen) {
		t.Fatal("lost origin privacy or first visit", got)
	}
	meta := filepath.Join(dir, sessionPath(other.ID, "meta.json"))
	other.Updated = owner.Updated.Add(time.Minute)
	if err := s.writeJSON(sessionPath(other.ID, "meta.json"), other); err != nil {
		t.Fatal(err)
	}
	if got := open("owner"); got.ID != owner.ID {
		t.Fatal(got)
	}
	rewriteSameSize(t, meta, func(data []byte) {
		copy(data, bytes.Replace(data, []byte(`"other"`), []byte(`"owner"`), 1))
	})
	if got := open("owner"); got.ID != other.ID {
		t.Fatal("missed reassigned session", got)
	}
	// A broken unrelated session must still block a scheduled reopen.
	rewriteSameSize(t, meta, func(data []byte) { data[0] = '!' })
	if _, err := s.OpenScheduled("owner", "daily"); err == nil || !strings.Contains(err.Error(), other.ID) {
		t.Fatal(err)
	}
	if err := os.Remove(meta); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open("owner", "cli", "local", "sender", 0); err == nil || !strings.Contains(err.Error(), other.ID) {
		t.Fatal(err)
	}
	if err := os.Mkdir(meta, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenScheduled("owner", "daily"); err == nil || !strings.Contains(err.Error(), other.ID) || strings.Contains(err.Error(), "meta.json") {
		t.Fatal("unreadable metadata", err)
	}
}

func TestRecentHistoryFollowsLog(t *testing.T) {
	s, dir := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "sender")
	if err != nil {
		t.Fatal(err)
	}
	var msgs []provider.Message
	appendTurn := func(turn ...provider.Message) {
		t.Helper()
		if err := s.Append(item.ID, "cli", "local", "sender", turn...); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, turn...)
	}
	check := func(n, start int) {
		t.Helper()
		got, err := s.History(item.ID, n)
		want := msgs[start:]
		// A nil tool input round-trips as the literal JSON null.
		actual, gotErr := json.Marshal(got)
		expected, wantErr := json.Marshal(want)
		if err != nil || gotErr != nil || wantErr != nil || !bytes.Equal(actual, expected) {
			t.Fatalf("limit %d got %d messages, want %d, err %v", n, len(got), len(want), err)
		}
		if len(got) > 0 {
			got[0].Content[0].Text = "caller mutation"
		}
	}
	check(0, 0)
	appendTurn(toolTurns(200)...)
	check(40, 160)
	check(0, 160)
	bad := provider.Message{Role: "assistant", Content: []provider.Block{{Input: json.RawMessage("{")}}}
	if err := s.Append(item.ID, "cli", "local", "sender", message("user", "text", "rollback"), bad); err == nil {
		t.Fatal("bad append succeeded")
	}
	check(40, 160)
	long := []provider.Message{message("user", "text", strings.Repeat("x", 70000))}
	mixed := message("user", "tool_result", "result")
	mixed.Content = append(mixed.Content, provider.Block{Type: "text", Text: "continuation"})
	for range 100 {
		long = append(long, mixed)
	}
	appendTurn(long...)
	if got, err := s.History(item.ID, 40); err != nil || len(got) != 101 || got[0].Text() != strings.Repeat("x", 70000) {
		t.Fatal("incomplete long turn", len(got), err)
	}
	// One complete 101-message turn starts at index 200.
	for _, n := range []int{40, 1, 3, 0} {
		check(n, 200)
	}
	check(400, 0)
	appendTurn(toolTurns(4)...)
	if got, err := s.History(item.ID, 40); err != nil || len(got) != 4 || got[0].Text() != "question 0" || got[3].Text() != "answer" {
		t.Fatal("incomplete following turn", len(got), err)
	}
	for _, n := range []int{40, 1, 3, 0} {
		check(n, 301)
	}
	check(400, 0)
	log := filepath.Join(dir, sessionPath(item.ID, "messages.jsonl"))
	rewriteSameSize(t, log, func(data []byte) {
		i := bytes.LastIndex(data, []byte("question 0"))
		copy(data[i:], "modified 0")
	})
	msgs[len(msgs)-4].Content[0].Text = "modified 0"
	check(40, 301)
	rewriteSameSize(t, log, func(data []byte) { data[0] = '!' })
	if got, err := s.History(item.ID, 40); err == nil || !strings.Contains(err.Error(), "line 0:") || got != nil {
		t.Fatal("missed earlier corruption", err)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if _, err := s.History(item.ID, 40); err == nil {
		t.Fatal("read missing log")
	}
}

func TestRecentHistoryCutoffAndTruncation(t *testing.T) {
	s, _ := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "sender")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(item.ID, "cli", "local", "sender", toolTurns(120)...); err != nil {
		t.Fatal(err)
	}
	check := func(first string) {
		t.Helper()
		got, err := s.History(item.ID, 40)
		if err != nil || len(got) != 40 || got[0].Text() != first {
			t.Fatalf("want 40 starting at %q, got %d, err %v", first, len(got), err)
		}
	}
	check("question 80")
	meta := sessionPath(item.ID, "meta.json")
	committed, err := s.Get(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A backdated cutoff can hide even records in the verified prefix.
	if err := s.writeJSON(meta, item); err != nil {
		t.Fatal(err)
	}
	if got, err := s.History(item.ID, 40); err != nil || got != nil {
		t.Fatal("read beyond cutoff", len(got), err)
	}
	if err := s.writeJSON(meta, committed); err != nil {
		t.Fatal(err)
	}
	log := sessionPath(item.ID, "messages.jsonl")
	data, err := s.root.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// Reopen with warm metadata and history after an interrupted append.
	if _, err := s.Open("owner", "cli", "local", "sender", 0); err != nil {
		t.Fatal(err)
	}
	check("question 80")
	marker := pendingAppend{Offset: int64(len(data)), PreviousUpdate: committed.Updated}
	if err := s.writeJSON(sessionPath(item.ID, pendingFile), marker); err != nil {
		t.Fatal(err)
	}
	if err := s.root.WriteFile(log, append(data, '{'), 0600); err != nil {
		t.Fatal(err)
	}
	check("question 80")
	if _, err := s.Open("owner", "cli", "local", "sender", 0); err != nil {
		t.Fatal(err)
	}
	if restored, err := s.root.ReadFile(log); err != nil || !bytes.Equal(restored, data) {
		t.Fatal("failed to restore warm log", err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	for _, n := range []int{100, 60} {
		check("question 80")
		// First truncate inside the retained window, then inside the prefix.
		if err := s.root.WriteFile(log, append(bytes.Join(lines[:n], nil), '{'), 0600); err != nil {
			t.Fatal(err)
		}
		check(fmt.Sprintf("question %d", n-40))
		if err := s.root.WriteFile(log, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check("question 80")
	// Replace every turn start in the tail with a continuation. The newest
	// turn now starts before the checkpoint.
	tail := bytes.ReplaceAll(bytes.Join(lines[80:], nil), []byte(`"Role":"user"`), []byte(`"Role":"tool"`))
	if err := s.root.WriteFile(log, append(bytes.Join(lines[:80], nil), tail...), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.History(item.ID, 40); err != nil || len(got) != 44 || got[0].Text() != "question 76" {
		t.Fatal("lost start of latest turn", len(got), err)
	}
}

// A cutoff inside the saved prefix must win even if the remaining 40
// records individually qualify. A short tail would mask this regression.
func TestRecentHistoryEarlierCutoffInsidePrefix(t *testing.T) {
	s, _ := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "sender")
	if err != nil {
		t.Fatal(err)
	}
	earlier := item.Updated.Add(-time.Hour)
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	for i, msg := range toolTurns(120) {
		at := earlier
		if i == 4 {
			at = item.Updated
		}
		if err := enc.Encode(record{Time: at, Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.root.WriteFile(sessionPath(item.ID, "messages.jsonl"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.History(item.ID, 40); err != nil || len(got) != 40 || got[0].Text() != "question 80" || s.recent.history[item.ID].lines != 80 {
		t.Fatal("missing warm prefix", len(got), err)
	}
	item.Updated = earlier
	if err := s.writeJSON(sessionPath(item.ID, "meta.json"), item); err != nil {
		t.Fatal(err)
	}
	if got, err := s.History(item.ID, 40); err != nil || len(got) != 4 || got[0].Text() != "question 0" {
		t.Fatal("read through a future record", len(got), err)
	}
}

func TestRecentHistoryRecoveryWithFreshWriter(t *testing.T) {
	for _, renamed := range []bool{false, true} {
		t.Run(fmt.Sprintf("renamed=%t", renamed), func(t *testing.T) {
			s, dir := testStore(t)
			item, err := s.NewSession("owner", "cli", "local", "sender")
			if err != nil {
				t.Fatal(err)
			}
			id := item.ID
			if err := s.Append(id, "cli", "local", "sender", toolTurns(120)...); err != nil {
				t.Fatal(err)
			}
			if _, err := s.History(id, 40); err != nil {
				t.Fatal(err)
			}
			before, err := s.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			info, err := s.root.Stat(sessionPath(id, "messages.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Append(id, "cli", "local", "sender", message("user", "text", "pending")); err != nil {
				t.Fatal(err)
			}
			marker := pendingAppend{Offset: info.Size(), PreviousUpdate: before.Updated}
			if err := s.writeJSON(sessionPath(id, pendingFile), marker); err != nil {
				t.Fatal(err)
			}
			want := "pending"
			if !renamed {
				if err := s.writeJSON(sessionPath(id, "meta.json"), before); err != nil {
					t.Fatal(err)
				}
				want = "answer"
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			fresh, err := NewStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Close()
			if _, err := fresh.LockSessions(); err != nil {
				t.Fatal(err)
			}
			if got, err := fresh.Open("owner", "cli", "local", "sender", 0); err != nil || got.ID != id {
				t.Fatal("reopen", err)
			}
			if _, err := fresh.root.Stat(sessionPath(id, pendingFile)); !os.IsNotExist(err) {
				t.Fatal("marker survived restart", err)
			}
			if got, err := fresh.History(id, 40); err != nil || len(got) == 0 || got[len(got)-1].Text() != want {
				t.Fatal("wrong recovery result", len(got), err)
			}
			if err := fresh.Append(id, "cli", "local", "sender", message("user", "text", "next")); err != nil {
				t.Fatal(err)
			}
			got, err := fresh.History(id, 40)
			if err != nil || len(got) < 2 || got[len(got)-2].Text() != want || got[len(got)-1].Text() != "next" {
				t.Fatal("append after recovery", len(got), err)
			}
		})
	}
}

func TestHistoryCheckpointBoundaries(t *testing.T) {
	s, _ := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 121; i++ {
		if err := s.Append(item.ID, "cli", "local", "owner", message("user", "text", fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
		if i%40 > 1 && i%40 != 39 {
			continue
		}
		for range 2 {
			got, err := s.History(item.ID, 40)
			if err != nil || len(got) != min(i, 40) {
				t.Fatal(i, len(got), err)
			}
			for j, m := range got {
				if m.Text() != fmt.Sprint(max(1, i-39)+j) {
					t.Fatal("unexpected message", i, j)
				}
			}
		}
	}
}

func TestRecentSessionLimitsAndUnlock(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	unlock, err := s.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	chat := strings.Repeat("x", 3*recentMetaBytes)
	large, err := s.NewSession("owner", "cli", chat, "sender")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Open("owner", "cli", chat, "sender", 0); err != nil || got.ID != large.ID {
		t.Fatal(got.ID, err)
	}
	if len(s.recent.metadata) != 0 || s.recent.buf.Cap() > 2*recentMetaBytes {
		t.Fatal("oversized metadata retained")
	}
	// Reuse a synthetic log across the fixtures. Only the directory and
	// metadata identify the session.
	var log bytes.Buffer
	for _, msg := range toolTurns(80) {
		if err := json.NewEncoder(&log).Encode(record{Time: large.Updated, Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	var last Session
	for i := range recentSessionLimit + 1 {
		last = Session{ID: fmt.Sprintf("item-%02d", i), User: "owner", Updated: large.Updated.Add(time.Minute)}
		if err := s.root.Mkdir(sessionPath(last.ID, ""), 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(last)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.root.WriteFile(sessionPath(last.ID, "meta.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := s.root.WriteFile(sessionPath(last.ID, "messages.jsonl"), log.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := s.History(last.ID, 40); err != nil || len(got) != 40 {
			t.Fatal(len(got), err)
		}
	}
	if got, err := s.Open("owner", "cli", "local", "sender", 0); err != nil || got.ID != last.ID {
		t.Fatal("tie break beyond cache limit", got.ID, err)
	}
	if len(s.recent.metadata) != recentSessionLimit || len(s.recent.history) == 0 || len(s.recent.history) > recentSessionLimit {
		t.Fatal("unexpected session cache size")
	}
	unlock()
	if got, err := s.History(last.ID, 40); err != nil || len(got) != 40 {
		t.Fatal(len(got), err)
	}
	if s.recent.metadata != nil || s.recent.history != nil || s.recent.buf.Cap() != 0 {
		t.Fatal("writer state after unlock")
	}
}

func TestRecentHistoryCorruptRecordAfterCheckpoint(t *testing.T) {
	s, dir := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "sender")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(item.ID, "cli", "local", "sender", toolTurns(120)...); err != nil {
		t.Fatal(err)
	}
	if got, err := s.History(item.ID, 40); err != nil || len(got) != 40 || s.recent.history[item.ID].lines != 80 {
		t.Fatal("expected checkpoint after 80 messages", err)
	}
	rewriteSameSize(t, filepath.Join(dir, sessionPath(item.ID, "messages.jsonl")), func(data []byte) {
		lines := bytes.Split(data, []byte{'\n'})
		lines[97][0] = '!'
	})
	if got, err := s.History(item.ID, 40); err == nil || !strings.Contains(err.Error(), "line 97:") || got != nil {
		t.Fatal("expected absolute line number and no partial history", err)
	}
}
