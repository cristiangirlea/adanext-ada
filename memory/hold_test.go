package memory

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDelegationHoldPerChatAndAcrossStores(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SetDelegationHold("owner", "cli", "local", true); !errors.Is(err, errWriterRequired) {
		t.Fatalf("hold without the writer lock: %v", err)
	}
	unlock, err := s.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		held, changed bool
	}{{true, true}, {true, false}} {
		if changed, err := s.SetDelegationHold("owner", "cli", "local", step.held); err != nil || changed != step.changed {
			t.Fatalf("SetDelegationHold(%t) = %t, %v", step.held, changed, err)
		}
	}
	for _, other := range [][3]string{{"owner", "cli", "other"}, {"owner", "echo", "local"}, {"someone", "cli", "local"}} {
		if held, err := s.DelegationHeld(other[0], other[1], other[2]); err != nil || held {
			t.Fatalf("%q held = %t, %v", other, held, err)
		}
	}
	if _, err := s.SetDelegationHold("owner", "cli", "", true); err == nil {
		t.Fatal("accepted an empty chat")
	}
	unlock()
	s.Close()

	// The hold outlives the process: a new store reads it until it is lifted.
	fresh, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if held, err := fresh.DelegationHeld("owner", "cli", "local"); err != nil || !held {
		t.Fatalf("held after reopening = %t, %v", held, err)
	}
	unlock, err = fresh.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, step := range []bool{true, false} {
		if changed, err := fresh.SetDelegationHold("owner", "cli", "local", false); err != nil || changed != step {
			t.Fatalf("release = %t, %v; want changed %t", changed, err, step)
		}
	}
	if held, err := fresh.DelegationHeld("owner", "cli", "local"); err != nil || held {
		t.Fatalf("held after release = %t, %v", held, err)
	}
	// An unreadable record is an error, never "not held".
	if err := os.WriteFile(filepath.Join(dir, holdsFile), []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.DelegationHeld("owner", "cli", "local"); err == nil {
		t.Fatal("a null holds file read as not held")
	}
}
