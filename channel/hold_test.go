package channel

import (
	"testing"

	"github.com/cristiangirlea/adanext-ada/memory"
)

// A command replayed after a restart was applied before the restart, so it
// answers with the state it left, not with "already" or "was not on hold".
func TestHoldCommandReplies(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	unlock, err := store.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, step := range []struct {
		text   string
		replay bool
		want   string
	}{
		{"/hold", false, HoldReply},
		{"/hold", false, AlreadyHeldReply},
		{"/hold", true, HoldReply},
		{"/release", false, ReleaseReply},
		{"/release", false, NotHeldReply},
		{"/release", true, ReleaseReply},
	} {
		reply, ok, err := HoldCommand(store, "owner", "echo", "chat", step.text, step.replay)
		if err != nil || !ok || reply != step.want {
			t.Fatalf("%s (replay %t) = %q, %t, %v; want %q", step.text, step.replay, reply, ok, err, step.want)
		}
	}
	if _, ok, _ := HoldCommand(store, "owner", "echo", "chat", "/hold please", false); ok {
		t.Fatal("took a longer message for the command")
	}
}
