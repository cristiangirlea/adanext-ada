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
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/config"
	"github.com/cristiangirlea/adanext-ada/internal/execgate/gatetest"
	"github.com/cristiangirlea/adanext-ada/isolation/isolationtest"
	"github.com/cristiangirlea/adanext-ada/schedule"
)

// isolateSettings adds container isolation with the fake runtime, a gate, a workspace and hrn to
// the settings at path, and points them at a model that asks to delegate once per turn and
// names a refusal it is told of. hrn's path leads nowhere. It returns the runtime.
func isolateSettings(t *testing.T, path string) string {
	t.Helper()
	config := t.TempDir()
	for _, name := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, config)
	}
	root := t.TempDir()
	task, _ := json.Marshal(map[string]string{"prompt": "edit the notes", "dir": root})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		switch {
		case bytes.Contains(body, []byte("refused while isolation.mode is container")):
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"delegation refused"}}]}`)
		default:
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call1","type":"function","function":{"name":"delegate_to_hrn","arguments":%q}}]}}]}`, task)
		}
	}))
	t.Cleanup(model.Close)
	settings := map[string]any{"data_dir": filepath.Dir(path), "owner": "Ada Owner"}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
	}
	gate := gatetest.Install(t, gatetest.Allow)
	runtime := isolationtest.Install(t)
	if providers, ok := settings["providers"].([]any); ok {
		// Keep the existing provider and its key setting; only its endpoint changes.
		providers[0].(map[string]any)["base_url"] = model.URL
	} else {
		settings["chat_provider"] = "local"
		settings["providers"] = []map[string]string{{"name": "local", "kind": "openai", "base_url": model.URL, "model": "test"}}
	}
	settings["workspace_roots"] = []string{root}
	settings["hrn"] = map[string]string{"mode": "auto", "backend": "local", "path": filepath.Join(t.TempDir(), "must-not-run")}
	settings["exec"] = gate
	settings["isolation"] = map[string]string{"mode": "container", "runtime": runtime, "image": "ada-test-image", "gate": gate.Path}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return runtime
}

func TestChatMayDelegateInContainerMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	isolateSettings(t, path)
	var output, diag bytes.Buffer
	in, w := io.Pipe()
	defer w.Close()
	prompts := make(promptSink, 8)
	done := make(chan error, 1)
	go func() {
		defer in.Close()
		done <- run(t.Context(), []string{"chat", "-config", path}, in, &output, io.MultiWriter(&diag, prompts))
	}()
	if _, err := io.WriteString(w, "edit\n"); err != nil {
		t.Fatal(err)
	}
	<-prompts // The session announcement precedes the approval prompt.
	code := promptCode(t, <-prompts)
	if _, err := fmt.Fprintln(w, code); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The user at this computer may delegate: the approval was asked and Ada went on to start
	// hrn, whose failed start ends the turn with a report.
	if !strings.Contains(diag.String(), "Ada asks to write:") || !strings.Contains(output.String(), "hrn could not run the task") || strings.Contains(output.String(), "isolation.mode") {
		t.Fatalf("chat output %q, stderr %q", output.String(), diag.String())
	}
}

func TestChannelTurnMayNotDelegateInContainerMode(t *testing.T) {
	f := newFixture(t)
	f.manifest()
	f.configure(map[string]any{"name": "echo", "allow": []string{"alice"}})
	isolateSettings(t, f.config)
	f.start()
	f.connect("echo")
	f.inbound("request", "alice", "edit", false)
	f.ack("request")
	prompt := f.delivery()
	f.delivered(prompt)
	f.press("alice", "room", prompt.ID, "approve")
	d := f.delivery()
	f.delivered(d)
	if d.Text != "delegation refused" {
		t.Fatalf("a channel turn delegated in container mode: %q", d.Text)
	}
}

func TestScheduledPromptMayNotDelegateInContainerMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	isolateSettings(t, path)
	// A readonly delegation needs no approval, so nothing but isolation stands before hrn.
	var settings map[string]any
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &settings) != nil {
		t.Fatal(err)
	}
	settings["hrn"].(map[string]any)["mode"] = "readonly"
	if data, err = json.Marshal(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	call := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), append([]string{"schedule", "-config", path}, args...), strings.NewReader(""), &out, &out); err != nil {
			t.Fatal(args, out.String(), err)
		}
		return strings.TrimSpace(out.String())
	}
	id := call("add", "-name", "edit", "-spec", "every 1m", "-prompt", "edit")
	if out := call("run", id); !strings.Contains(out, "delegation refused") || strings.Contains(out, "hrn could not run the task") {
		t.Fatalf("a scheduled prompt delegated in container mode: %q", out)
	}
}

func TestScheduleRunUsesAContainer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	runtime := isolateSettings(t, path)
	call := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), append([]string{"schedule", "-config", path}, args...), strings.NewReader(""), &out, &out); err != nil {
			t.Fatal(args, out.String(), err)
		}
		return strings.TrimSpace(out.String())
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	id := call("add", "-spec", "every 1m", "-timeout", "30s", "-script", "--", exe, "-test.run=^$")
	if out := call("run", id); !strings.Contains(out, "exit 0") {
		t.Fatal(out)
	}
	if calls := isolationtest.Calls(t, runtime, "run"); len(calls) != 2 {
		t.Fatalf("ada schedule run did not run the job in a container: %d calls", len(calls))
	}
}

func TestServeSchedulerUsesAContainer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	runtime := isolateSettings(t, path)
	settings, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	app, err := buildConversation(settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Tools.Close(); app.Store.Close() })
	unlock, err := app.Store.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	s := newServeService(settings, app, io.Discard)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.Scheduler.Store.Add(schedule.Job{Kind: "script", Spec: "every 1m", Argv: []string{exe, "-test.run=^$"}, Budget: schedule.Budget{Timeout: 30 * time.Second}}, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Scheduler.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	runs, err := s.Scheduler.Store.Runs(1)
	if err != nil || len(runs) != 1 || runs[0].Job != job.ID || runs[0].Status != "exit 0" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if calls := isolationtest.Calls(t, runtime, "run"); len(calls) != 2 {
		t.Fatalf("the serve scheduler did not run the job in a container: %d calls", len(calls))
	}
}
