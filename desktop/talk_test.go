package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type talkModel struct{}

func (talkModel) Name() string { return "fake" }
func (talkModel) Complete(_ context.Context, r provider.Request) (provider.Response, error) {
	if strings.HasPrefix(r.Messages[len(r.Messages)-1].Text(), "break") {
		return provider.Response{}, errors.New("model down")
	}
	if last := r.Messages[len(r.Messages)-1].Content[0]; last.Type == "tool_result" {
		return provider.Response{Content: []provider.Block{{Type: "text", Text: "<b>" + last.Text + "</b>\u202e"}}}, nil
	}
	return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "write", ID: "call", Input: json.RawMessage(`{"note":"\u202e"}`)}}}, nil
}

type talkTool struct{}

func (talkTool) Spec() provider.ToolSpec { return provider.ToolSpec{Name: "write"} }
func (talkTool) Effect() tool.Effect     { return tool.Write }
func (talkTool) Run(context.Context, json.RawMessage) (string, error) {
	return "written", nil
}

func TestTalk(t *testing.T) {
	f := start(t, loopback)
	if status, _ := f.request(f.client, "GET", "/api/talk", nil, nil); status != 401 {
		t.Fatal("the conversation needs no sign-in", status)
	}
	f.signIn(f.client)
	f.act("talk/say", map[string]any{"text": "not serving yet"}, 409)
	tools := &tool.Registry{Recorder: approval.Log(f.dir), ApprovalTimeout: time.Minute}
	if err := tools.Add(talkTool{}); err != nil {
		t.Fatal(err)
	}
	f.service.Loop = &loop.Loop{Provider: talkModel{}, Tools: tools}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.service.Serve(ctx, f.dir, nil) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	until := func(what string, ok func(talkView) bool) talkView {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var view talkView
			f.get("/api/talk", &view)
			if ok(view) {
				return view
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s: %+v", what, view)
			}
		}
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		status, text := f.request(f.client, "POST", "/api/talk/say", map[string]any{"text": "please \u202e write"}, nil)
		if status == 200 {
			break
		}
		if status != 409 || time.Now().After(deadline) {
			t.Fatal(status, text)
		}
	}
	view := until("the request", func(v talkView) bool { return len(v.Asks) == 1 })
	ask := view.Asks[0]
	if !view.Busy || len(view.Waiting) != 1 || ask.Tool != "write" || strings.Contains(view.Waiting[0]+ask.Summary, "\u202e") {
		t.Fatalf("view = %+v", view)
	}
	f.act("talk/answer", map[string]any{"id": ask.ID}, 409)
	f.act("talk/answer", map[string]any{"id": "other", "approve": true}, 409)
	if text := f.act("talk/answer", map[string]any{"id": ask.ID, "approve": true}, 200); !strings.Contains(text, "Approved.") {
		t.Fatal(text)
	}
	f.act("talk/answer", map[string]any{"id": ask.ID, "approve": true}, 409)
	view = until("the answer", func(v talkView) bool { return !v.Busy && len(v.Waiting) == 0 })
	if len(view.Messages) != 3 || view.Messages[1].Tools[0] != "write" || !strings.HasPrefix(view.Messages[2].Text, "<b>written</b>") || strings.Contains(view.Messages[0].Text+view.Messages[2].Text, "\u202e") {
		t.Fatalf("messages = %+v", view.Messages)
	}
	var same talkView
	if f.get("/api/talk?since="+strconv.FormatInt(view.Version, 10), &same); same.Messages != nil || same.Version != view.Version {
		t.Fatalf("an unchanged conversation was sent again: %+v", same)
	}
	f.act("talk/say", map[string]any{"text": "break \u202e it"}, 200)
	view = until("the failed message", func(v talkView) bool { return !v.Busy && len(v.Failed) == 1 })
	if view.Failed[0].Text != `break \u202e it` || len(view.Messages) != 3 {
		t.Fatalf("view = %+v", view)
	}
	f.act("talk/dismiss", map[string]any{"id": view.Failed[0].ID}, 200)
	if f.get("/api/talk", &view); len(view.Failed) != 0 {
		t.Fatalf("still kept: %+v", view.Failed)
	}
	if strings.Contains(f.logged(), "please") || strings.Contains(f.logged(), "break") {
		t.Fatal("the conversation is in the log", f.logged())
	}
}

func TestRepeatedFaultIsLoggedOnce(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	f.write("sessions/broken/meta.json", "not a session")
	broken := func() {
		t.Helper()
		for range 3 {
			if status, text := f.request(f.client, "GET", "/api/talk", nil, nil); status != 500 {
				t.Fatal(status, text)
			}
		}
	}
	broken()
	if n := strings.Count(f.logged(), "desktop talk:"); n != 1 {
		t.Fatalf("logged %d times: %s", n, f.logged())
	}
	if err := os.RemoveAll(filepath.Join(f.dir, "sessions", "broken")); err != nil {
		t.Fatal(err)
	}
	f.get("/api/talk", new(talkView))
	f.write("sessions/broken/meta.json", "not a session")
	broken()
	if n := strings.Count(f.logged(), "desktop talk:"); n != 2 {
		t.Fatalf("a fault that came back: logged %d times: %s", n, f.logged())
	}
}
