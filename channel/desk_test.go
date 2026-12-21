package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type deskModel func(context.Context, provider.Request) (provider.Response, error)

func (deskModel) Name() string { return "fake" }
func (m deskModel) Complete(ctx context.Context, r provider.Request) (provider.Response, error) {
	return m(ctx, r)
}

func says(text string) (provider.Response, error) {
	return provider.Response{Content: []provider.Block{{Type: "text", Text: text}}}, nil
}

func lastText(r provider.Request) string { return r.Messages[len(r.Messages)-1].Text() }

type deskFixture struct {
	*Desk
	t    *testing.T
	stop func() error
	mu   sync.Mutex
	log  []string
}

func startDesk(t *testing.T, model deskModel, tools *tool.Registry, channels ...Settings) *deskFixture {
	t.Helper()
	dir := t.TempDir()
	store, err := memory.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	unlock, err := store.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	f := &deskFixture{t: t}
	s := &Service{Store: store, Loop: &loop.Loop{Provider: model, Tools: tools}, Owner: "owner", Idle: time.Hour, History: 40, Status: func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.log = append(f.log, line)
	}}
	if f.Desk, err = s.NewDesk(); err != nil {
		t.Fatal(err)
	}
	if err := f.Say("too early"); err == nil {
		t.Fatal("a message was taken before Ada serves")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, dir, channels) }()
	f.stop = sync.OnceValue(func() error { cancel(); return <-done })
	t.Cleanup(func() {
		if err := f.stop(); err != nil {
			t.Error(err)
		}
	})
	f.until("serving", func(DeskView) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.users != nil })
	return f
}

func (f *deskFixture) until(what string, ok func(DeskView) bool) DeskView {
	f.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		view, err := f.View(0)
		if err != nil {
			f.t.Fatal(err)
		}
		if ok(view) {
			return view
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("waiting for %s: %+v", what, view)
		}
	}
}

func (f *deskFixture) say(text string) {
	f.t.Helper()
	if err := f.Say(text); err != nil {
		f.t.Fatal(err)
	}
}

func idle(v DeskView) bool { return !v.Busy && len(v.Waiting) == 0 }

func TestDeskConversation(t *testing.T) {
	f := startDesk(t, func(_ context.Context, r provider.Request) (provider.Response, error) {
		return says(fmt.Sprintf("%d: %s", len(r.Messages), lastText(r)))
	}, nil)
	f.say(" hello ")
	f.until("an answer", func(v DeskView) bool { return idle(v) && len(v.Messages) == 2 })
	f.say("again")
	view := f.until("a second answer", func(v DeskView) bool { return idle(v) && len(v.Messages) == 4 })
	want := []DeskMessage{{Role: "user", Text: "hello"}, {Role: "assistant", Text: "1: hello"}, {Role: "user", Text: "again"}, {Role: "assistant", Text: "3: again"}}
	if !reflect.DeepEqual(view.Messages, want) {
		t.Fatalf("messages = %+v", view.Messages)
	}
	if same, err := f.View(view.Version); err != nil || same.Messages != nil || same.Version != view.Version {
		t.Fatal("an unchanged conversation was read again", same, err)
	}
	f.say("/new")
	if view = f.until("a new session", func(v DeskView) bool { return idle(v) && len(v.Messages) == 0 }); view.Notice != "Started a new session." {
		t.Fatal(view.Notice)
	}
	if err := f.Say("  "); err == nil {
		t.Fatal("an empty message was taken")
	}
	f.say("/hold")
	if held, err := f.service.Store.DelegationHeld("owner", "cli", "desktop"); err != nil || !held {
		t.Fatal("not held", err)
	}
	if view, err := f.View(0); err != nil || view.Notice != HoldReply {
		t.Fatal(view.Notice, err)
	}
	if err := f.stop(); err != nil {
		t.Fatal(err)
	}
	if err := f.Say("too late"); err == nil {
		t.Fatal("a message was taken after Ada stopped")
	}
	if view, err := f.View(0); err != nil || len(view.Waiting) != 0 {
		t.Fatal("a refused message waits", view.Waiting, err)
	}
}

func TestDeskKeepsTheWordsOfAFailedTurn(t *testing.T) {
	f := startDesk(t, func(context.Context, provider.Request) (provider.Response, error) {
		return provider.Response{}, errors.New("secret model failure")
	}, nil)
	f.say("remember the milk")
	f.say("and the bread")
	f.say("/new")
	view := f.until("the failures", func(v DeskView) bool { return idle(v) && v.Notice != "" })
	if len(view.Failed) != 2 || view.Failed[0].Text != "remember the milk" || view.Failed[1].Text != "and the bread" || len(view.Messages) != 0 {
		t.Fatalf("view = %+v", view)
	}
	f.Dismiss(view.Failed[0].ID)
	if view, err := f.View(0); err != nil || len(view.Failed) != 1 || view.Failed[0].Text != "and the bread" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(strings.Join(f.log, "\n"), "desktop conversation turn: ") {
		t.Fatal("the failure is not in the log", f.log)
	}
}

func TestDeskStopDropsWhatWaits(t *testing.T) {
	started := make(chan struct{}, 1)
	f := startDesk(t, func(ctx context.Context, _ provider.Request) (provider.Response, error) {
		started <- struct{}{}
		<-ctx.Done()
		return provider.Response{}, ctx.Err()
	}, nil)
	for i := range deskWaiting {
		f.say(fmt.Sprint("message ", i))
	}
	<-started
	if err := f.Say("one too many"); err == nil {
		t.Fatal("the queue has no limit")
	}
	if view, err := f.View(0); err != nil || !view.Busy || len(view.Waiting) != deskWaiting || view.Waiting[0] != "message 0" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	f.say("/stop")
	view := f.until("the stop", idle)
	if view.Notice != fmt.Sprintf("Stopped. %d waiting messages were dropped.", deskWaiting-1) || len(view.Messages) != 0 {
		t.Fatalf("view = %+v", view)
	}
}

type deskWrite struct{ ran atomic.Int32 }

func (*deskWrite) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "write"} }
func (*deskWrite) Effect() tool.Effect     { return tool.Write }
func (w *deskWrite) Run(context.Context, json.RawMessage) (string, error) {
	w.ran.Add(1)
	return "written", nil
}

// deskLocal records whether a turn counted as started at this computer.
type deskLocal struct{ local, ran atomic.Bool }

func (*deskLocal) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "where"} }
func (*deskLocal) Effect() tool.Effect     { return tool.Read }
func (l *deskLocal) Run(ctx context.Context, _ json.RawMessage) (string, error) {
	l.local.Store(isolation.Local(ctx))
	l.ran.Store(true)
	return "noted", nil
}

// The desktop shares the chats' session, so isolation treats its turns as started from outside.
func TestDeskTurnsAreNotLocal(t *testing.T) {
	where := new(deskLocal)
	tools := &tool.Registry{}
	if err := tools.Add(where); err != nil {
		t.Fatal(err)
	}
	f := startDesk(t, func(_ context.Context, r provider.Request) (provider.Response, error) {
		if last := r.Messages[len(r.Messages)-1].Content[0]; last.Type == "tool_result" {
			return says(last.Text)
		}
		return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "where", ID: "call", Input: json.RawMessage(`{}`)}}}, nil
	}, tools)
	f.say("where am I")
	f.until("an answer", func(v DeskView) bool { return idle(v) && len(v.Messages) == 3 })
	if !where.ran.Load() || where.local.Load() {
		t.Fatalf("ran = %v, local = %v", where.ran.Load(), where.local.Load())
	}
	if !(isolation.Settings{Mode: isolation.Container, Image: "alpine"}).Isolated(t.Context()) {
		t.Fatal("work from outside this computer does not count as isolated")
	}
}

func TestDeskApproval(t *testing.T) {
	for _, answer := range []string{"approve", "deny", "expire", "stop"} {
		t.Run(answer, func(t *testing.T) {
			write, dir := new(deskWrite), t.TempDir()
			tools := &tool.Registry{Recorder: approval.Log(dir), ApprovalTimeout: time.Minute}
			if answer == "expire" {
				tools.ApprovalTimeout = 500 * time.Millisecond
			}
			if err := tools.Add(write); err != nil {
				t.Fatal(err)
			}
			f := startDesk(t, func(_ context.Context, r provider.Request) (provider.Response, error) {
				if last := r.Messages[len(r.Messages)-1].Content[0]; last.Type == "tool_result" {
					return says(last.Text)
				}
				return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "write", ID: "call", Input: json.RawMessage(`{"item":1}`)}}}, nil
			}, tools)
			f.say("write it")
			ask := f.until("the request", func(v DeskView) bool { return len(v.Asks) == 1 }).Asks[0]
			if ask.Tool != "write" || ask.Effect != "write" || !strings.Contains(ask.Summary, `"item":1`) {
				t.Fatalf("ask = %+v", ask)
			}
			if f.Say("approve") == nil || f.Decide("other", true) == nil {
				t.Fatal("something else than the button answered")
			}
			if write.ran.Load() != 0 {
				t.Fatal("ran before the answer")
			}
			switch answer {
			case "approve", "deny":
				if err := f.Decide(ask.ID, answer == "approve"); err != nil {
					t.Fatal(err)
				}
			case "stop":
				f.say("/stop")
			}
			f.until("the end", func(v DeskView) bool { return idle(v) && len(v.Asks) == 0 })
			if err := f.Decide(ask.ID, true); err == nil {
				t.Fatal("an old request was answered again")
			}
			if ran := write.ran.Load() == 1; ran != (answer == "approve") {
				t.Fatal("ran = ", ran)
			}
		})
	}
}

func TestDeskStaysWhenAChannelBreaks(t *testing.T) {
	f := startDesk(t, func(context.Context, provider.Request) (provider.Response, error) { return says("here") }, nil,
		Settings{Name: "broken", Enabled: true, Path: "missing-plugin"})
	f.say("still there?")
	f.until("an answer", func(v DeskView) bool { return idle(v) && len(v.Messages) == 2 })
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(strings.Join(f.log, "\n"), "broken") {
		t.Fatal("the broken channel was not reported", f.log)
	}
}

func TestDeskRefusesWhileStopping(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Service{Store: store, Owner: "owner"}
	desk, err := s.NewDesk()
	if err != nil {
		t.Fatal(err)
	}
	// A plugin that is slow to exit keeps Serve here: told to stop, but not finished.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.users, s.serving = map[string]*queue{}, ctx
	if err := desk.Say("too late"); err == nil {
		t.Fatal("a message was taken while Ada stops")
	}
	if s.enqueue("owner", job{ctx: ctx}) {
		t.Fatal("a turn was queued while Ada stops")
	}
	if view, err := desk.View(0); err != nil || view.Busy || len(view.Waiting) != 0 {
		t.Fatalf("view = %+v, %v", view, err)
	}
}

func TestDeskVersionGrowsOverARestart(t *testing.T) {
	f := startDesk(t, func(context.Context, provider.Request) (provider.Response, error) { return says("ok") }, nil)
	f.say("hello")
	before := f.until("an answer", idle).Version
	if err := f.stop(); err != nil {
		t.Fatal(err)
	}
	again, err := f.service.NewDesk()
	if err != nil {
		t.Fatal(err)
	}
	if view, err := again.View(before); err != nil || view.Version <= before || len(view.Messages) != 2 {
		t.Fatalf("after version %d: %+v, %v", before, view, err)
	}
}
