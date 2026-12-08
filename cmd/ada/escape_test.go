package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
)

// Invisible characters are written as UTF-8 bytes so the source stays plain ASCII.
const (
	rlo     = "\xe2\x80\xae" // U+202E
	lineSep = "\xe2\x80\xa8" // U+2028
	zwsp    = "\xe2\x80\x8b" // U+200B
	bs      = `\`
)

func TestChatEscapesTurnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Messages[len(req.Messages)-1].Content == "fail" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, "bad\x1b[2J\n\tfake line\x1b]0;title\x07"+rlo+"end")
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	config := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(config, fmt.Appendf(nil, `{"data_dir":%q,"providers":[{"name":"test","kind":"openai","base_url":%q}],"chat_provider":"test"}`, t.TempDir(), srv.URL), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostics bytes.Buffer
	err := run(t.Context(), []string{"chat", "-config", config}, strings.NewReader("fail\nnext\n"), &out, &diagnostics)
	if err != nil || out.String() != "answer\n" {
		t.Fatalf("chat = %q, %v", out.String(), err)
	}
	// One line for the session ID and exactly one for the error: the body's line break must not start a line.
	lines := strings.Split(strings.TrimSuffix(diagnostics.String(), "\n"), "\n")
	want := ": bad" + bs + "x1b[2J" + bs + "n" + bs + "tfake line" + bs + "x1b]0;title" + bs + "a" + bs + "u202eend"
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "Session ") || !strings.HasPrefix(lines[1], "complete conversation: model request returned HTTP 400") || !strings.HasSuffix(lines[1], want) {
		t.Fatalf("stderr = %q, want a second line ending in %q", diagnostics.String(), want)
	}
}

func TestStoredValuesPrintEscaped(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	config := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(config, fmt.Appendf(nil, `{"data_dir":%q,"providers":[{"name":"test","kind":"openai","base_url":"http://127.0.0.1:1"}],"chat_provider":"test"}`, dataDir), 0600); err != nil {
		t.Fatal(err)
	}
	channel, chat, sender := "chan"+zwsp, "room"+rlo+"x"+lineSep+"y", "bob"+rlo
	factText := "likes " + rlo + "tea"
	// Setup holds the store and its session lock; the defers release both even when it fails.
	var updated time.Time
	var sessionID, factID string
	func() {
		s, err := memory.NewStore(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
		unlock, err := s.LockSessions()
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		session, err := s.NewSession("owner", channel, chat, sender)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Append(session.ID, channel, chat, sender, provider.Message{Role: "user", Content: []provider.Block{{Type: "text", Text: "hello there"}}}); err != nil {
			t.Fatal(err)
		}
		listed, err := s.List("owner", 1)
		if err != nil || len(listed) != 1 {
			t.Fatal(listed, err)
		}
		fact, err := s.AddFact("owner", factText, "cli")
		if err != nil {
			t.Fatal(err)
		}
		sessionID, updated, factID = session.ID, listed[0].Updated, fact.ID
	}()
	invoke := func(args ...string) string {
		t.Helper()
		var out, diagnostics bytes.Buffer
		args = slices.Insert(args, 1, "-config", config)
		if err := run(t.Context(), args, strings.NewReader(""), &out, &diagnostics); err != nil {
			t.Fatal(args, err, diagnostics.String())
		}
		return out.String()
	}
	origin := "chan" + bs + "u200b/room" + bs + "u202ex" + bs + "u2028y/bob" + bs + "u202e"
	wantSessions := sessionID + "\t" + updated.Format(time.RFC3339Nano) + "\t" + origin + "\thello there\n"
	if out := invoke("sessions"); out != wantSessions {
		t.Fatalf("sessions = %q, want %q", out, wantSessions)
	}
	wantFacts := factID + "\tlikes " + bs + "u202etea\n"
	if out := invoke("profile", "list"); out != wantFacts {
		t.Fatalf("profile list = %q, want %q", out, wantFacts)
	}

	// Escaping is for display only: the stored values keep their characters.
	s, err := memory.NewStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stored, err := s.List("owner", 1)
	if err != nil || len(stored) != 1 || len(stored[0].Origins) != 1 || stored[0].Origins[0].Channel != channel || stored[0].Origins[0].Chat != chat || stored[0].Origins[0].Sender != sender {
		t.Fatal(stored, err)
	}
	facts, err := s.ReadFacts("owner")
	if err != nil || len(facts) != 1 || facts[0].Text != factText {
		t.Fatal(facts, err)
	}
}
