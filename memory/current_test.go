package memory

import (
	"testing"
	"time"
)

func TestCurrentNamesTheSessionOpenContinues(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	unlock, err := s.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, ok, err := s.Current("owner", time.Hour); err != nil || ok {
		t.Fatal("a session before any", ok, err)
	}
	mine, err := s.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	// Newer sessions of a job or another person are not the owner's conversation.
	if _, err := s.createSession("owner", Origin{Channel: "schedule", Chat: "job", Sender: "owner", FirstSeen: time.Now().UTC().Add(time.Minute)}, InboundRef{}, "job"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewSession("guest", "echo", "room", "guest"); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.Current("owner", time.Hour); err != nil || !ok || got.ID != mine.ID || len(got.Origins) != 1 {
		t.Fatal(got, ok, err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, ok, err := s.Current("owner", time.Millisecond); err != nil || ok {
		t.Fatal("an idle session is still current", ok, err)
	}
	if _, _, err := s.Current("", time.Hour); err == nil {
		t.Fatal("no user")
	}
}
