package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/channel"
	"github.com/cristiangirlea/adanext-ada/loop"
)

// A small model asks to delegate even when told to wait; the hold, set in an
// earlier chat, keeps the call from reaching hrn or an approval prompt.
func TestChatHoldKeepsDelegationBack(t *testing.T) {
	root := t.TempDir()
	task, _ := json.Marshal(map[string]string{"prompt": "plan the fix", "dir": root, "purpose": "plan"})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		switch calls.Add(1) {
		case 1:
			if bytes.Contains(body, []byte("/hold")) {
				t.Error("the hold command reached the model")
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call1","type":"function","function":{"name":"delegate_to_hrn","arguments":%q}}]}}]}`, task)
		case 2:
			if !bytes.Contains(body, []byte("delegation on hold")) {
				t.Errorf("the held call's result is missing from the model request: %s", body)
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"I read the issue and will wait."}}]}`)
		default:
			t.Error("unexpected extra model call")
			http.Error(w, "extra call", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	raw := fmt.Sprintf(`{"data_dir":%q,"owner":"Ada Owner","chat_provider":"local","providers":[{"name":"local","kind":"openai","base_url":%q,"model":"test"}],"workspace_roots":[%q],"hrn":{"mode":"auto","backend":"local","path":%q}}`, dir, server.URL, root, filepath.Join(dir, "must-not-run"))
	if err := os.WriteFile(settings, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	chat := func(input string) (string, string) {
		t.Helper()
		var out, diag bytes.Buffer
		if err := run(t.Context(), []string{"chat", "-config", settings}, strings.NewReader(input), &out, &diag); err != nil {
			t.Fatalf("chat: %v; stderr %q", err, diag.String())
		}
		return out.String(), diag.String()
	}

	out, _ := chat("/hold\n/hold\n")
	if want := channel.HoldReply + "\n" + channel.AlreadyHeldReply + "\n"; out != want || calls.Load() != 0 {
		t.Fatalf("hold output = %q, want %q; model calls = %d", out, want, calls.Load())
	}
	// A new chat keeps the hold: only /release lifts it.
	out, diag := chat("start work on the issue\n/release\n/release\n")
	if calls.Load() != 2 || strings.Contains(diag, "Ada asks to") {
		t.Fatalf("model calls = %d; stderr %q", calls.Load(), diag)
	}
	if want := "I read the issue and will wait.\n\n" + loop.HeldNote + "\n" + channel.ReleaseReply + "\n" + channel.NotHeldReply + "\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	// A hold Ada cannot change is reported on stderr, and the chat goes on.
	if err := os.WriteFile(filepath.Join(dir, "holds.json"), []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	out, diag = chat("/hold\n/release\n")
	if out != "" || strings.Count(diag, "holds.json") != 2 {
		t.Fatalf("broken hold file: output %q, stderr %q", out, diag)
	}
}

// A hold sent during a turn is answered at once, and a channel turn reads it for its own chat.
func TestChannelHoldAnswersAtOnceAndHoldsDelegation(t *testing.T) {
	f := newFixture(t)
	f.manifest()
	f.configure(map[string]any{"name": "echo", "allow": []string{"alice"}})
	data, err := os.ReadFile(f.config)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	// Readonly delegations ask for no approval, so only the hold keeps this one from starting hrn.
	settings["workspace_roots"] = []string{f.dir}
	settings["hrn"] = map[string]string{"mode": "readonly", "backend": "local", "path": filepath.Join(f.dir, "must-not-run")}
	if data, err = json.Marshal(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.config, data, 0600); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.connect("echo")
	reply := func(id, text string) string {
		t.Helper()
		f.inbound(id, "alice", text, false)
		f.ack(id)
		d := f.delivery()
		f.delivered(d)
		return d.Text
	}
	f.inbound("running", "alice", "wait, then delegate", false)
	f.ack("running")
	select {
	case <-f.blocking:
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not start")
	}
	// Answered at once, and read by the running turn's delegation that follows.
	if got := reply("hold", "/hold"); got != channel.HoldReply {
		t.Fatalf("hold during a turn = %q", got)
	}
	f.release <- struct{}{}
	if d := f.delivery(); d.Text != "model answer\n\n"+loop.HeldNote {
		t.Fatalf("running turn = %q", d.Text)
	} else {
		f.delivered(d)
	}
	if got, want := reply("ask", "delegate now"), "model answer\n\n"+loop.HeldNote; got != want {
		t.Fatalf("held turn = %q, want %q", got, want)
	}
	if got := reply("release", "/release"); got != channel.ReleaseReply {
		t.Fatalf("release = %q", got)
	}
	if got := reply("again", "/release"); got != channel.NotHeldReply {
		t.Fatalf("second release = %q", got)
	}
	// A hold file Ada cannot read holds every delegation and answers commands without stopping the channel.
	if err := os.WriteFile(filepath.Join(f.dir, "holds.json"), []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := reply("broken", "/release"); got != channel.HoldFailedReply {
		t.Fatalf("release with a broken hold file = %q", got)
	}
	if got, want := reply("still", "delegate now"), "model answer\n\n"+loop.UnreadableHoldNote; got != want {
		t.Fatalf("turn with a broken hold file = %q, want %q", got, want)
	}
	f.shutdown()
	if f.calls.Load() != 6 {
		t.Fatalf("model calls = %d, want two for each of three held turns", f.calls.Load())
	}
}
