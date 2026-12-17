package memory

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Hold the writer until every open is waiting. The calls then share a
// single snapshot without relying on filesystem timing or a sleep.
func queuedOpens(t *testing.T, s *Store, wantFailure string, users ...string) []Session {
	t.Helper()
	got := make([]Session, len(users))
	done := make(chan error, len(users))
	overflows := make(chan struct{}, len(users))
	s.opens.testOverflow = func() { overflows <- struct{}{} }
	s.mu.Lock()
	deadline := time.Now().Add(5 * time.Second)
	for i, user := range users {
		go func() {
			var err error
			if strings.HasPrefix(user, "job-") {
				got[i], err = s.OpenScheduled("owner", user)
			} else {
				got[i], err = s.Open(user, "cli", "local", user, 0)
			}
			done <- err
		}()
		if i >= recentSessionLimit {
			select {
			case <-overflows:
			case <-time.After(5 * time.Second):
				s.mu.Unlock()
				t.Fatal("overflow caller did not take the fallback")
			}
			continue
		}
		for {
			s.opens.mu.Lock()
			count := len(s.opens.waiting)
			s.opens.mu.Unlock()
			if count == i+1 {
				break
			}
			if time.Now().After(deadline) {
				s.mu.Unlock()
				t.Fatal("request did not join the waiting group")
			}
			runtime.Gosched()
		}
	}
	s.mu.Unlock()
	timeout := time.After(10 * time.Second)
	for range users {
		select {
		case err := <-done:
			if wantFailure == "unlocked" {
				if err != errWriterRequired {
					t.Fatal("expected writer lock error", err)
				}
			} else if wantFailure == "corrupt" {
				if err == nil || !strings.Contains(err.Error(), "zzzz-invalid") {
					t.Fatal("missing late error", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		case <-timeout:
			t.Fatal("blocked caller")
		}
	}
	return got
}

func TestQueuedOpens(t *testing.T) {
	s, _ := testStore(t)
	for _, who := range []string{"owner", "other"} {
		if _, err := s.NewSession(who, "cli", "local", who); err != nil {
			t.Fatal(err)
		}
	}
	got := queuedOpens(t, s, "", "owner", "other", "owner", "job-a", "job-a", "job-b", "owner", "new", "new")
	if got[0].User != "owner" || got[1].User != "other" || got[0].ID != got[2].ID || got[6].ID != got[0].ID ||
		got[3].ScheduledJob != "job-a" || got[3].ID != got[4].ID || got[5].ScheduledJob != "job-b" || got[3].ID == got[5].ID ||
		got[7].User != "new" || got[7].ID != got[8].ID {
		t.Fatal("wrong session after concurrent opens")
	}
	got[2].Origins[0].Chat = "changed"
	if got[0].Origins[0].Chat != "local" {
		t.Fatal("shared writable data")
	}
	// A new call must inspect all files, even for an unrelated user.
	if err := s.root.WriteFile(sessionPath(got[1].ID, "meta.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open("owner", "cli", "local", "owner", 0); err == nil {
		t.Fatal("missed corruption")
	}
}

func TestPublicOpensBeyondQueueLimit(t *testing.T) {
	s, _ := testStore(t)
	users := make([]string, recentSessionLimit+1)
	ids := make(map[string]string)
	for i := range users {
		name := fmt.Sprintf("owner%d", i%3)
		users[i] = name
		if ids[name] == "" {
			r, err := s.NewSession(name, "cli", "local", name)
			if err != nil {
				t.Fatal(err)
			}
			ids[name] = r.ID
		}
	}
	for i, r := range queuedOpens(t, s, "", users...) {
		if r.ID != ids[users[i]] || r.User != users[i] {
			t.Fatal("wrong owner at queue capacity", i)
		}
	}
}

func TestQueuedOpensDiscardSelectedSessionsOnLaterReadError(t *testing.T) {
	s, _ := testStore(t)
	for _, user := range []string{"owner", "other"} {
		item, err := s.NewSession(user, "cli", "local", user)
		if err != nil {
			t.Fatal(err)
		}
		if item.ID >= "zzzz-invalid" {
			t.Fatal("fixture order")
		}
	}
	if err := s.root.Mkdir(sessionPath("zzzz-invalid", ""), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.root.WriteFile(sessionPath("zzzz-invalid", "meta.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, item := range queuedOpens(t, s, "corrupt", "owner", "other", "owner") {
		if !reflect.DeepEqual(item, Session{}) {
			t.Fatal("partial result after metadata error")
		}
	}
}

func TestArrivalDuringScanSeesReplacement(t *testing.T) {
	s, _ := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		session Session
		err     error
	}
	launch := func() <-chan answer {
		result := make(chan answer, 1)
		go func() { got, e := s.Open("owner", "cli", "local", "owner", 0); result <- answer{got, e} }()
		return result
	}
	// The first caller enters waitOpen with the writer held. Its scan stops
	// just after selecting the original metadata and before returning it.
	selected, resume := make(chan struct{}), make(chan struct{})
	resumed := false
	defer func() {
		if !resumed {
			close(resume)
		}
	}()
	s.opens.testAfterScan = func() {
		// Called under Store.mu. Only pause the first group.
		s.opens.testAfterScan = nil
		close(selected)
		<-resume
	}
	waitQueued := func() bool {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s.opens.mu.Lock()
			count := len(s.opens.waiting)
			s.opens.mu.Unlock()
			if count == 1 {
				return true
			}
			runtime.Gosched()
		}
		return false
	}
	s.mu.Lock()
	first := launch()
	queued := waitQueued()
	s.mu.Unlock()
	if !queued {
		t.Fatal("leader did not queue")
	}
	select {
	case <-selected:
	case <-time.After(5 * time.Second):
		t.Fatal("no scan")
	}
	s.opens.mu.Lock()
	closed := len(s.opens.waiting) == 0
	s.opens.mu.Unlock()
	if !closed {
		t.Fatal("group still admits callers during scan")
	}
	later := launch()
	if !waitQueued() {
		t.Fatal("later caller did not form a new group")
	}
	item.User = "other"
	if err := s.writeJSON(sessionPath(item.ID, "meta.json"), item); err != nil {
		t.Fatal(err)
	}
	close(resume)
	resumed = true
	for i, ch := range []<-chan answer{first, later} {
		select {
		case got := <-ch:
			if got.err != nil || got.session.ID == "" || got.session.User != "owner" || (got.session.ID == item.ID) != (i == 0) {
				t.Fatal("unexpected selection", i, got.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("blocked caller", i)
		}
	}
}

func TestSharedScanStopsAfterMutation(t *testing.T) {
	s, _ := testStore(t)
	before, err := s.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	r := func() *openRequest {
		return &openRequest{user: "owner", origin: Origin{Channel: "cli", Chat: "local", Sender: "owner"}}
	}
	a, b, c := r(), r(), r()
	a.origin.Private = true
	b.origin.Private = true
	s.mu.Lock()
	scans := 0
	load := func(id string) (Session, error) { scans++; return s.openMetadata(id) }
	s.openMany([]*openRequest{a, b, c}, load)
	s.mu.Unlock()
	if a.err != nil || b.err != nil || c.err != nil || scans != 2 || b.result.ID != before.ID || !b.result.Origins[0].Private || c.result.Origins[0].Private {
		t.Fatal("stale origin or unexpected scan count", scans)
	}
	a, b = r(), r()
	a.idle = time.Nanosecond
	before.Updated = time.Now().Add(-time.Hour)
	if err := s.writeJSON(sessionPath(before.ID, "meta.json"), before); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.openMany([]*openRequest{a, b}, s.openMetadata)
	s.mu.Unlock()
	if a.err != nil || b.err != nil || a.result.ID == before.ID || a.result.ID != b.result.ID {
		t.Fatal("missed idle rollover")
	}
}

func TestFullOpenQueueUsesIndependentScan(t *testing.T) {
	s, _ := testStore(t)
	item, err := s.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	users := make([]string, recentSessionLimit+1)
	for i := range users {
		users[i] = "owner"
	}
	scans := 0
	s.opens.testAfterScan = func() { scans++ }
	for _, got := range queuedOpens(t, s, "", users...) {
		if got.ID != item.ID {
			t.Fatal("wrong session after overflow")
		}
	}
	if scans != 2 {
		t.Fatalf("got %d scans, want one group and one overflow", scans)
	}
}

func TestSharedScanFailsClosed(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	unlock, err := s.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewSession("owner", "cli", "local", "owner"); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	for _, got := range queuedOpens(t, s, "unlocked", "owner", "other", "job-a") {
		if !reflect.DeepEqual(got, Session{}) {
			t.Fatal("returned a session without the writer lock")
		}
	}
}

func TestQueuedOpensAfterWriterClose(t *testing.T) {
	s, _ := testStore(t)
	if _, err := s.NewSession("owner", "cli", "local", "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, got := range queuedOpens(t, s, "unlocked", "owner", "other", "job-a") {
		if !reflect.DeepEqual(got, Session{}) {
			t.Fatal("returned a session after close")
		}
	}
}
