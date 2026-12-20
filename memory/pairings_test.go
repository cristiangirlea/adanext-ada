package memory

import (
	"testing"
	"time"
)

func TestPairingsListsOnlyLiveRequests(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	offer := func(sender string, at time.Time) string {
		t.Helper()
		code, err := s.offerPairing(Pairing{Channel: "echo", Chat: "room", Sender: sender, Name: sender}, at)
		if err != nil || code == "" {
			t.Fatal(sender, code, err)
		}
		return code
	}
	offer("expired", now.Add(-time.Hour))
	used := offer("used", now.Add(-2*time.Minute))
	offer("later", now)
	offer("sooner", now.Add(-time.Minute))
	if _, err := s.Pair(used, "owner"); err != nil {
		t.Fatal(err)
	}
	links, waiting, err := s.Pairings()
	if err != nil || len(links) != 1 || links[0] != (Link{"echo", "used", "owner"}) {
		t.Fatal(links, err)
	}
	if len(waiting) != 2 || waiting[0].Sender != "sooner" || waiting[1].Sender != "later" {
		t.Fatalf("waiting = %+v", waiting)
	}
}
