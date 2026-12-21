package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/channel"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

// countOrWrite counts the messages it sees, asks to write, or blocks until released, as the message says.
type countOrWrite struct{ blocked, release chan struct{} }

func (countOrWrite) Name() string { return "test" }
func (m countOrWrite) Complete(ctx context.Context, r provider.Request) (provider.Response, error) {
	last := r.Messages[len(r.Messages)-1]
	if last.Text() == "block" {
		m.blocked <- struct{}{}
		select {
		case <-m.release:
		case <-ctx.Done():
			return provider.Response{}, ctx.Err()
		}
	}
	block := provider.Block{Type: "text", Text: fmt.Sprintf("%d messages", len(r.Messages))}
	switch {
	case last.Content[0].Type == "tool_result":
		block.Text = last.Content[0].Text
	case last.Text() == "write" || last.Text() == "delegate":
		block = provider.Block{Type: "tool_use", Name: last.Text(), ID: "call", Input: json.RawMessage(`{}`)}
	}
	return provider.Response{Content: []provider.Block{block}}, nil
}

type countDelegations struct{ atomic.Int32 }

func (*countDelegations) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "delegate"} }
func (*countDelegations) Effect() tool.Effect     { return tool.DelegateEffect }
func (c *countDelegations) Run(context.Context, json.RawMessage) (string, error) {
	c.Add(1)
	return "delegated", nil
}

// deskChat is one owner with a chat channel and the desktop.
type deskChat struct {
	*fixture
	*channel.Desk
	model       countOrWrite
	write       *writeTool
	delegations countDelegations
}

func startDeskChat(t *testing.T) *deskChat {
	t.Helper()
	f := newFixture(t)
	f.manifest()
	store, err := memory.NewStore(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	unlock, err := store.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	d := &deskChat{fixture: f, write: new(writeTool), model: countOrWrite{make(chan struct{}, 1), make(chan struct{})}}
	registry := &tool.Registry{Recorder: approval.Log(f.dir), ApprovalTimeout: time.Minute}
	for _, offered := range []tool.Tool{d.write, &d.delegations} {
		if err := registry.Add(offered); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LANG", langKey)
	s := channel.Service{WithoutEnv: []string{"LANG"}, Store: store, Loop: &loop.Loop{Provider: d.model, Tools: registry}, Owner: "owner", Idle: time.Hour, History: 40}
	if d.Desk, err = s.NewDesk(); err != nil {
		t.Fatal(err)
	}
	f.startServer(func(ctx context.Context) error {
		return s.Serve(ctx, f.dir, []channel.Settings{{Name: "echo", Enabled: true, Path: filepath.Join(f.dir, "ada-fake-channel"+filepath.Ext(os.Args[0])), Allow: []string{"alice"}}})
	})
	f.connect("echo")
	return d
}

func (d *deskChat) until(what string, ok func(channel.DeskView) bool) channel.DeskView {
	d.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		view, err := d.View(0)
		if err != nil {
			d.t.Fatal(err)
		}
		if ok(view) {
			return view
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("waiting for %s: %+v", what, view)
		}
	}
}

func (d *deskChat) say(text string) {
	d.t.Helper()
	if err := d.Say(text); err != nil {
		d.t.Fatal(err)
	}
}

func (d *deskChat) chat(id, text string) {
	d.t.Helper()
	d.inbound(id, "alice", text, false)
	d.ack(id)
}

func (d *deskChat) answered(want string) {
	d.t.Helper()
	got := d.delivery()
	if got.Text != want {
		d.t.Fatalf("the chat got %q, want %q", got.Text, want)
	}
	d.delivered(got)
}

func (d *deskChat) running() {
	d.t.Helper()
	select {
	case <-d.model.blocked:
	case <-time.After(20 * time.Second):
		d.t.Fatal("the turn did not start")
	}
}

func TestChatAndDesktopTakeTurns(t *testing.T) {
	f := startDeskChat(t)
	f.chat("slow", "block")
	f.running()
	f.say("meanwhile")
	if view, err := f.View(0); err != nil || !view.Busy || len(view.Waiting) != 1 || len(view.Messages) != 0 {
		t.Fatalf("view = %+v, %v", view, err)
	}
	f.model.release <- struct{}{}
	f.answered("1 messages")
	view := f.until("the desktop's turn", func(v channel.DeskView) bool { return !v.Busy && len(v.Messages) == 4 })
	if view.Messages[3].Text != "3 messages" {
		t.Fatalf("the desktop's turn did not see the chat's: %+v", view.Messages)
	}
	f.say("block")
	f.running()
	f.chat("after", "and now")
	f.model.release <- struct{}{}
	f.answered("7 messages")
	f.onlySession()
}

func TestStopReachesChatAndDesktop(t *testing.T) {
	f := startDeskChat(t)
	f.say("block")
	f.running()
	f.say("dropped by the chat")
	f.chat("stop", "/stop")
	f.answered("Stopped. 1 waiting message was dropped.")
	f.until("the desktop to be idle", func(v channel.DeskView) bool { return !v.Busy && len(v.Waiting) == 0 })

	f.chat("slow", "block")
	f.running()
	f.chat("dropped", "dropped by the desktop")
	f.say("/stop")
	if view := f.until("the end", func(v channel.DeskView) bool { return !v.Busy }); view.Notice != "Stopped. 1 waiting message was dropped." || len(view.Messages) != 0 {
		t.Fatalf("view = %+v", view)
	}
	f.shutdown()
	inbox, err := os.ReadFile(filepath.Join(f.dir, "channels", "echo", "inbox.jsonl"))
	if err != nil || !strings.Contains(string(inbox), `"processed":"dropped"`) {
		t.Fatalf("the dropped chat message would come back: %s, %v", inbox, err)
	}
}

func TestDesktopHoldIsForTheDesktopOnly(t *testing.T) {
	f := startDeskChat(t)
	delegate := func(want int) string {
		t.Helper()
		f.say("delegate")
		view := f.until("the desktop's turn", func(v channel.DeskView) bool { return !v.Busy && len(v.Messages) == want })
		return view.Messages[want-1].Text
	}
	f.say("/hold")
	if got := delegate(3); !strings.HasSuffix(got, loop.HeldNote) || f.delegations.Load() != 0 {
		t.Fatalf("held on the desktop: %q, %d delegations", got, f.delegations.Load())
	}
	f.chat("chat", "delegate")
	if d := f.delivery(); d.Text != "delegated" || f.delegations.Load() != 1 {
		t.Fatalf("the desktop's hold reached the chat: %q", d.Text)
	} else {
		f.delivered(d)
	}
	f.say("/release")
	if got := delegate(9); got != "delegated" || f.delegations.Load() != 2 {
		t.Fatalf("after /release: %q, %d delegations", got, f.delegations.Load())
	}
}

func TestConversationMovesBetweenChatAndDesktop(t *testing.T) {
	f := startDeskChat(t)
	f.chat("first", "from the chat")
	f.answered("1 messages")
	view := f.until("the chat's messages", func(v channel.DeskView) bool { return len(v.Messages) == 2 })
	if view.Messages[0].Text != "from the chat" {
		t.Fatalf("messages = %+v", view.Messages)
	}
	f.say("from the desktop")
	view = f.until("the desktop's answer", func(v channel.DeskView) bool { return !v.Busy && len(v.Messages) == 4 })
	if view.Messages[3].Text != "3 messages" {
		t.Fatalf("messages = %+v", view.Messages)
	}
	// The next delivery is the answer to the chat, so the desktop's own answer was not sent there.
	f.chat("second", "back in the chat")
	f.answered("5 messages")

	// A request belongs to the surface that asked for the turn.
	f.chat("third", "write")
	prompt := f.delivery()
	f.delivered(prompt)
	if len(prompt.Buttons) != 2 {
		t.Fatalf("prompt = %+v", prompt)
	}
	if view, err := f.View(0); err != nil || len(view.Asks) != 0 || !view.Busy {
		t.Fatalf("the chat's request is on the desktop: %+v, %v", view, err)
	}
	if err := f.Decide(prompt.ID, true); err == nil || f.write.ran.Load() {
		t.Fatal("the desktop answered the chat's request")
	}
	f.press("alice", "room", prompt.ID, "deny")
	f.delivered(f.delivery())

	f.say("write")
	ask := f.until("the desktop's request", func(v channel.DeskView) bool { return len(v.Asks) == 1 }).Asks[0]
	f.press("alice", "room", ask.ID[:12], "approve")
	if f.write.ran.Load() {
		t.Fatal("the chat answered the desktop's request")
	}
	if err := f.Decide(ask.ID, true); err != nil {
		t.Fatal(err)
	}
	f.until("the end", func(v channel.DeskView) bool { return !v.Busy })
	if !f.write.ran.Load() {
		t.Fatal("approved, but not run")
	}
	if got, err := f.cli("approvals"); err != nil || !strings.Contains(got, "\tdesktop\t") {
		t.Fatalf("approval log = %q %v", got, err)
	}
	f.onlySession()
}
