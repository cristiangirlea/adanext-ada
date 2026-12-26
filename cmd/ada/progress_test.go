package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/channel"
	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

func fakeDelegatedRun(t *testing.T) {
	t.Setenv("HRN_TEST_KNOWLEDGE_HELPER", "1")
	t.Setenv("HRN_TEST_RUN_STATUS", "ok")
	t.Setenv("HRN_TEST_RUN_EVENTS", "1")
}

func TestChatShowsDelegatedProgress(t *testing.T) {
	fakeDelegatedRun(t)
	output, diag := chatDelegation(t)
	want := "hrn run " + firstRun + " started\nhrn shell: go test ./...\nhrn run " + firstRun + " ended: ok\n"
	if output != "Done.\n" || !strings.Contains(diag, want) {
		t.Fatalf("stdout %q, stderr %q", output, diag)
	}
}

func TestChatWarnsAfterGateStop(t *testing.T) {
	fakeDelegatedRun(t)
	t.Setenv("HRN_TEST_RUN_STATUS", "error")
	t.Setenv("HRN_TEST_RUN_ERROR", "gate: stopped: command outside the gate")
	output, diag := chatDelegation(t)
	if !strings.Contains(output, "may have run") || !strings.Contains(output, firstRun) || strings.Contains(output, "try again") {
		t.Fatalf("stdout %q, stderr %q", output, diag)
	}
}

func chatDelegation(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	task, _ := json.Marshal(map[string]string{"prompt": "look at the tests", "dir": root})
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		calls++
		if calls == 1 {
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call1","type":"function","function":{"name":"delegate_to_hrn","arguments":%q}}]}}]}`, task)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Done."}}]}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	raw := fmt.Sprintf(`{"data_dir":%q,"owner":"Ada Owner","chat_provider":"local","providers":[{"name":"local","kind":"openai","base_url":%q,"model":"test"}],"workspace_roots":[%q],"hrn":{"mode":"readonly","backend":"local","path":%q}}`, dir, server.URL, root, os.Args[0])
	if err := os.WriteFile(settings, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	var output, diag bytes.Buffer
	if err := run(t.Context(), []string{"chat", "-config", settings}, strings.NewReader("check\n"), &output, &diag); err != nil {
		t.Fatal(err, diag.String())
	}
	return output.String(), diag.String()
}

type delegateOnce struct{ task json.RawMessage }

func (delegateOnce) Name() string { return "test" }
func (d delegateOnce) Complete(_ context.Context, r provider.Request) (provider.Response, error) {
	last := r.Messages[len(r.Messages)-1].Content[0]
	if last.Type == "tool_result" {
		return provider.Response{Content: []provider.Block{{Type: "text", Text: "Done."}}}, nil
	}
	return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "delegate_to_hrn", ID: "call", Input: d.task}}}, nil
}

func TestChannelShowsDelegatedProgress(t *testing.T) {
	fakeDelegatedRun(t)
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
	root := t.TempDir()
	registry := &tool.Registry{Recorder: approval.Log(f.dir), ApprovalTimeout: time.Minute}
	if err := registry.Add(tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "local"}); err != nil {
		t.Fatal(err)
	}
	task, _ := json.Marshal(map[string]string{"prompt": "look at the tests", "dir": root})
	t.Setenv("LANG", langKey)
	s := channel.Service{WithoutEnv: []string{"LANG"}, Store: store, Loop: &loop.Loop{Provider: delegateOnce{task}, Tools: registry}, Owner: "owner", Idle: time.Hour, History: 40, Status: func(string) {}}
	f.startServer(func(ctx context.Context) error {
		return s.Serve(ctx, f.dir, []channel.Settings{{Name: "echo", Enabled: true, Path: filepath.Join(f.dir, "ada-fake-channel"+filepath.Ext(os.Args[0])), Allow: []string{"alice"}}})
	})
	f.connect("echo")
	f.inbound("request", "alice", "check the tests", false)
	f.ack("request")
	var texts []string
	for range 3 {
		d := f.delivery()
		if d.ReplyTo == nil || *d.ReplyTo != "request" {
			t.Fatalf("delivery %+v does not answer the message", d)
		}
		texts = append(texts, d.Text)
		f.delivered(d)
	}
	want := []string{"hrn run " + firstRun + " started", "hrn shell: go test ./...\nhrn run " + firstRun + " ended: ok", "Done."}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Fatalf("deliveries = %q", texts)
	}
}
