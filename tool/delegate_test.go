package tool_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type codingProvider struct {
	input json.RawMessage
}

func (codingProvider) Name() string { return "fake" }
func (p codingProvider) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	last := req.Messages[len(req.Messages)-1]
	if last.Content[0].Type == "tool_result" {
		return provider.Response{Content: []provider.Block{{Type: "text", Text: last.Content[0].Text}}}, nil
	}
	return provider.Response{Content: []provider.Block{{Type: "tool_use", Name: "delegate_to_hrn", ID: "coding", Input: p.input}}}, nil
}

func TestCodingDelegation(t *testing.T) {
	t.Setenv("HRN_TEST_DELEGATE", "1")
	root := t.TempDir()
	r := new(tool.Registry)
	if err := r.Add(tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured"}); err != nil {
		t.Fatal(err)
	}
	for _, override := range []string{"", "mode", "backend", "failed"} {
		t.Run("delegation "+override, func(t *testing.T) {
			input := map[string]string{"prompt": "change the code", "dir": root, "purpose": "implement"}
			switch override {
			case "mode", "backend":
				input[override] = "override"
			case "failed":
				t.Setenv("HRN_TEST_DELEGATE", "failed")
			}
			raw, _ := json.Marshal(input)
			l := loop.Loop{Provider: codingProvider{raw}, Tools: r}
			answer, history, err := l.Turn(t.Context(), nil, "Update this repo")
			if err != nil || len(history) != 4 {
				t.Fatalf("Turn = %q, %v, %v", answer, history, err)
			}
			result := history[2].Content[0]
			if override == "failed" {
				if !result.IsError || !strings.Contains(answer, "failed") || !strings.Contains(answer, "succeeded-run") || !strings.Contains(answer, "readonly code analysis") {
					t.Fatalf("failed delegation result = %+v", result)
				}
			} else if override != "" {
				if !result.IsError || !strings.Contains(answer, "unknown field") {
					t.Fatalf("override result = %+v", result)
				}
			} else {
				if result.IsError {
					t.Fatalf("delegation failed: %s", answer)
				}
				for _, want := range []string{"readonly code analysis", "succeeded-run", "configured", "ok"} {
					if !strings.Contains(answer, want) {
						t.Errorf("answer %q does not contain %q", answer, want)
					}
				}
			}
		})
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("HRN_TEST_DELEGATE") != "" {
		runDelegateHelper()
	}
	os.Exit(m.Run())
}

func runDelegateHelper() {
	if marker := os.Getenv("HRN_TEST_DELEGATE_STARTED"); marker != "" {
		// One line per start, so a test can count the runs.
		f, err := os.OpenFile(marker, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err == nil {
			_, err = f.WriteString("started\n")
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	fmt.Println(`{"v":1,"seq":1,"type":"hello","protocol":"v1"}`)
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		os.Exit(2)
	}
	var start struct {
		AttemptID string `json:"attempt_id"`
		Task      map[string]string
	}
	mode := "readonly"
	if os.Getenv("HRN_TEST_DELEGATE") == "auto" {
		mode = "auto"
	}
	if json.Unmarshal(scanner.Bytes(), &start) != nil || start.Task["mode"] != mode ||
		start.Task["timeout"] != "30m0s" || start.Task["backend"] != "configured" ||
		start.Task["purpose"] != "implement" || start.Task["prompt"] != "change the code" || start.Task["dir"] == "" {
		fmt.Fprintln(os.Stderr, "unexpected delegation task")
		os.Exit(2)
	}
	behaviour := os.Getenv("HRN_TEST_DELEGATE")
	if after := os.Getenv("HRN_TEST_DELEGATE_HANG_AFTER"); after != "" && startsBefore() == after {
		behaviour = "hang"
	}
	stream := os.Getenv("HRN_TEST_DELEGATE_STREAM")
	switch stream {
	case "unacknowledged":
		os.Exit(0)
	case "mismatch":
		fmt.Println(`{"v":1,"seq":2,"type":"rejected","attempt_id":"other","error":{"code":"unsupported","message":"no"}}`)
		os.Exit(2)
	}
	switch behaviour {
	case "rejected":
		fmt.Printf(`{"v":1,"seq":2,"type":"rejected","attempt_id":%q,"error":{"code":"denied","message":"no"}}`+"\n", start.AttemptID)
		os.Exit(0)
	case "noresult":
		fmt.Printf(`{"v":1,"seq":2,"type":"accepted","attempt_id":%q,"run_id":"succeeded-run"}`+"\n", start.AttemptID)
		os.Exit(0)
	case "hang":
		fmt.Printf(`{"v":1,"seq":2,"type":"accepted","attempt_id":%q,"run_id":"succeeded-run"}`+"\n", start.AttemptID)
		fmt.Printf(`{"v":1,"seq":3,"type":"event","attempt_id":%q,"run_id":"succeeded-run","event":{"kind":"tool_call","tool":"shell","text":"sleep"}}`+"\n", start.AttemptID)
		scanner.Scan() // the cancel message
		os.Exit(0)
	}
	runID := "succeeded-run"
	if id := os.Getenv("HRN_TEST_DELEGATE_RUN_ID"); id != "" {
		runID = id
	}
	quotedRunID, _ := json.Marshal(runID)
	fmt.Printf(`{"v":1,"seq":2,"type":"accepted","attempt_id":%q,"run_id":%s}`+"\n", start.AttemptID, quotedRunID)
	seq := 3
	events := []map[string]any(nil)
	if os.Getenv("HRN_TEST_DELEGATE_EVENTS") != "" {
		events = delegateEvents()
	}
	if custom := os.Getenv("HRN_TEST_DELEGATE_CUSTOM_EVENTS"); custom != "" {
		if err := json.Unmarshal([]byte(custom), &events); err != nil {
			panic(err)
		}
	}
	{
		for _, e := range events {
			line, _ := json.Marshal(map[string]any{"v": 1, "seq": seq, "type": "event", "attempt_id": start.AttemptID, "run_id": runID, "event": e})
			fmt.Println(string(line))
			seq++
		}
	}
	status := "ok"
	if os.Getenv("HRN_TEST_DELEGATE") == "failed" {
		status = "failed"
	}
	if custom := os.Getenv("HRN_TEST_DELEGATE_STATUS"); custom != "" {
		status = custom
	}
	if after := os.Getenv("HRN_TEST_DELEGATE_OK_AFTER"); after != "" {
		if startsBefore() == after {
			status = "ok"
		}
	}
	final := "readonly code analysis"
	if custom := os.Getenv("HRN_TEST_DELEGATE_FINAL"); custom != "" {
		final = custom
	}
	switch stream {
	case "eof":
		os.Exit(0)
	case "truncated":
		fmt.Print(`{"v":1,"seq":3,`)
		os.Exit(0)
	}
	fmt.Printf(`{"v":1,"seq":%d,"type":"result","attempt_id":%q,"run_id":%s,"result":{"status":%q,"backend":"configured","final":%s,"error":%s}}`+"\n", seq, start.AttemptID, quotedRunID, status, mustJSON(final), mustJSON(os.Getenv("HRN_TEST_DELEGATE_ERROR")))
	if stream == "trailing" {
		fmt.Println("{")
	}
	os.Exit(0)
}

// startsBefore counts the fake hrn runs started before this one.
func startsBefore() string {
	data, err := os.ReadFile(os.Getenv("HRN_TEST_DELEGATE_STARTED"))
	if err != nil {
		return ""
	}
	return fmt.Sprint(strings.Count(string(data), "\n") - 1)
}

func TestDelegateSchema(t *testing.T) {
	var schema struct {
		Properties map[string]struct{ Enum []string }
	}
	if err := json.Unmarshal((tool.Delegate{}).Spec().InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties["backend"]; ok {
		t.Error("schema includes model-controlled backend")
	}
	if got := schema.Properties["purpose"].Enum; !slices.Equal(got, []string{"review", "debug", "implement", "refactor", "test", "research", "plan", "ops"}) {
		t.Errorf("purpose enum = %v", got)
	}
}

func TestDelegateRefusals(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	for _, tc := range []struct{ name, dir, mode, purpose, want string }{
		{"yolo", root, "yolo", "review", "readonly"},
		{"unset mode", root, "", "review", "readonly"},
		{"invalid purpose", root, "readonly", "coding", "purpose"},
		{"empty purpose", root, "readonly", "", "purpose"},
		{"outside", outside, "readonly", "review", "outside the configured roots"},
		{"symlink", filepath.Join(root, "link"), "readonly", "review", "outside the configured roots"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "symlink" {
				if err := os.Symlink(outside, tc.dir); err != nil {
					t.Skip(err)
				}
			}
			d := tool.Delegate{Roots: []string{root}, Mode: tc.mode, Backend: "configured", Options: hrnexec.Options{HRNPath: filepath.Join(root, "must-not-run")}}
			input, _ := json.Marshal(map[string]string{"prompt": "review", "dir": tc.dir, "purpose": tc.purpose})
			if _, err := d.Run(t.Context(), input); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDelegateRequiresConfiguredBackend(t *testing.T) {
	root := t.TempDir()
	d := tool.Delegate{Roots: []string{root}, Mode: "readonly", Options: hrnexec.Options{HRNPath: filepath.Join(root, "must-not-run")}}
	input, _ := json.Marshal(map[string]string{"prompt": "review", "dir": root, "purpose": "review"})
	if _, err := d.Run(t.Context(), input); err == nil || !strings.Contains(err.Error(), "hrn.backend is required") {
		t.Fatalf("Run = %v", err)
	}
}

func TestDelegateRefusedFromOutsideWhenIsolated(t *testing.T) {
	t.Setenv("HRN_TEST_DELEGATE", "1")
	root := t.TempDir()
	raw, _ := json.Marshal(map[string]string{"prompt": "change the code", "dir": root, "purpose": "implement"})
	d := tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: filepath.Join(t.TempDir(), "must-not-start")}, Mode: "readonly", Backend: "configured",
		Isolation: isolation.Settings{Mode: isolation.Container, Image: "ada-test-image", Gate: filepath.Join(root, "gate")}}
	if _, err := d.Run(t.Context(), raw); err == nil || !strings.Contains(err.Error(), "isolation.mode is container") {
		t.Fatalf("a chat or schedule delegation ran while isolated: %v", err)
	}
	account := d
	account.Isolation = isolation.Settings{Mode: isolation.User, Account: "ada-work", Work: root}
	if _, err := account.Run(t.Context(), raw); err == nil || !strings.Contains(err.Error(), "isolation.mode is user") {
		t.Fatalf("a chat or schedule delegation ran while the account mode is on: %v", err)
	}
	d.Options.HRNPath = os.Args[0]
	if got, err := d.Run(isolation.WithLocal(t.Context()), raw); err != nil || !strings.Contains(got, "succeeded-run") {
		t.Fatalf("a local delegation = %q, %v", got, err)
	}
	d.Isolation.Mode = isolation.None
	if got, err := d.Run(t.Context(), raw); err != nil || !strings.Contains(got, "succeeded-run") {
		t.Fatalf("without isolation = %q, %v", got, err)
	}
}

func TestDelegateResultSaysWhatRan(t *testing.T) {
	root := t.TempDir()
	d := tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured"}
	input, _ := json.Marshal(map[string]string{"prompt": "change the code", "dir": root, "purpose": "implement"})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ADA_TEST_DEPLOY_TOKEN", "deploy-token-value-1234")
	t.Setenv("ADA_TEST_PRIVATE_KEY", "key-line-one-AAAA\nkey-line-two-BBBB")
	var many []map[string]any
	for i := range 25 {
		many = append(many, map[string]any{"kind": "tool_call", "tool": "Bash", "text": fmt.Sprintf("step %d", i)}, map[string]any{"kind": "tool_result", "tool": "Bash"})
	}
	manyEvents, _ := json.Marshal(many)
	secret, _ := json.Marshal([]map[string]any{
		{"kind": "tool_call", "tool": "bash", "text": "curl -H 'Authorization: Bearer sk-abcdefghijklmnopqrstuvwxyz' https://example.invalid"},
		{"kind": "tool_result", "tool": "bash", "text": "ok"},
		{"kind": "tool_call", "tool": "bash", "text": "deploy --key deploy-token-value-1234 " + filepath.Join(home, "repo")},
		{"kind": "tool_result", "tool": "bash"},
		{"kind": "tool_call", "tool": "mcp__deploy-token-value-1234__run", "text": "x"},
		{"kind": "tool_call", "tool": "bash", "text": "cat > key <<EOF\nkey-line-one-AAAA\nkey-line-two-BBBB\nEOF"},
		{"kind": "tool_result", "tool": "bash"},
	})
	for _, tc := range []struct {
		name, events, status string
		want, absent         []string
	}{
		{"no commands", `[{"kind":"tool_call","tool":"Read","text":"parse.go"},{"kind":"tool_result","tool":"Read","text":"package cv"},{"kind":"tool_call","tool":"Edit","text":"parse.go"},{"kind":"tool_result","tool":"Edit","text":"updated"}]`, "",
			[]string{"executed no shell commands, so it ran no tests, builds or other checks", "Other tool calls: Edit 1, Read 1", "only from a check tool's output"}, []string{"- no error"}},
		{"tools that may run commands", `[{"kind":"tool_call","tool":"Read","text":"parse.go"},{"kind":"tool_call","tool":"mcp__desktop__start_process","text":"go test ./..."}]`, "",
			[]string{"reported no shell commands, but it called other tools that may run commands", "mcp__desktop__start_process 1"}, []string{"ran no tests"}},
		{"refused test", `[{"kind":"tool_call","tool":"Bash","text":"go test ./..."},{"kind":"tool_result","tool":"Bash","text":"go test needs approval","is_error":true},{"kind":"tool_call","tool":"PowerShell","text":"gofmt -l ."},{"kind":"tool_result","tool":"PowerShell","text":""},{"kind":"tool_call","tool":"shell","text":"go vet ./..."}]`, "",
			[]string{"Shell commands the run ran or tried (3):", "- failed or refused: go test ./...", "- no error reported: gofmt -l .", "- no result: go vet ./...", "not a check result"}, []string{"ran no tests"}},
		{"every shell name", `[{"kind":"tool_call","tool":"run_command","text":"a"},{"kind":"tool_call","tool":"run_shell_command","text":"b"},{"kind":"tool_call","tool":"powershell","text":"c"},{"kind":"tool_call","tool":"command_execution","text":"d"},{"kind":"tool_call","tool":"exec_command","text":"e"},{"kind":"tool_call","tool":"local_shell","text":"f"}]`, "",
			[]string{"ran or tried (6):", "- no result: a\n", "- no result: f\n"}, []string{"Other tool calls"}},
		{"multi-line command", `[{"kind":"tool_call","tool":"Bash","text":"# run the tests\ncd apps/api\r\ngo test ./..."},{"kind":"tool_result","tool":"Bash"}]`, "",
			[]string{"- no error reported: # run the tests cd apps/api go test ./...\n"}, nil},
		{"background", `[{"kind":"tool_call","tool":"Bash","text":"go test ./...","input":{"command":"go test ./...","run_in_background":true}},{"kind":"tool_result","tool":"Bash","text":"running in background"}]`, "",
			[]string{"- started in the background, outcome not known: go test ./..."}, []string{"no error reported: go test"}},
		{"results out of order", `[{"kind":"tool_call","tool":"Bash","text":"go test ./..."},{"kind":"tool_call","tool":"Bash","text":"ls"},{"kind":"tool_result","tool":"Bash","text":"a.go"},{"kind":"tool_result","tool":"","text":"subagent"},{"kind":"tool_result","tool":"Bash","text":"FAIL","is_error":true}]`, "",
			[]string{"- outcome not known: it ran alongside other commands and not all of them succeeded: go test ./...", "- outcome not known: it ran alongside other commands and not all of them succeeded: ls"}, []string{"no error reported"}},
		{"parallel and all fine", `[{"kind":"tool_call","tool":"Bash","text":"go vet ./..."},{"kind":"tool_call","tool":"Bash","text":"go test ./..."},{"kind":"tool_result","tool":"Bash"},{"kind":"tool_result","tool":"Bash"}]`, "",
			[]string{"- no error reported: go vet ./...", "- no error reported: go test ./..."}, nil},
		{"no record", `[]`, "",
			[]string{"reported no tool calls", "cannot tell which commands it ran"}, []string{"ran no tests"}},
		{"secret", string(secret), "",
			[]string{"- no error reported: curl -H 'Authorization: Bearer [redacted]' https://example.invalid", "- no error reported: deploy --key [redacted] ~", "mcp__[redacted]__run 1"},
			[]string{"sk-abcdefghijklmnopqrstuvwxyz", "deploy-token-value-1234", home, "AAAA", "BBBB"}},
		{"malformed inputs", `[{"kind":"tool_call","tool":"Bash","text":"go test ./...","input":"x"},{"kind":"tool_result","tool":"Bash"},{"kind":"tool_call","tool":"Bash","text":"go vet ./...","input":{"run_in_background":"true"}},{"kind":"tool_result","tool":"Bash"}]`, "",
			[]string{"- no error reported: go test ./...", "- no error reported: go vet ./..."}, nil},
		{"result missing", `[{"kind":"tool_call","tool":"Bash","text":"go test ./..."},{"kind":"tool_call","tool":"Bash","text":"ls"},{"kind":"tool_result","tool":"Bash"}]`, "",
			[]string{"- outcome not known: it ran alongside other commands and not every result was reported: go test ./..."}, []string{"not all of them succeeded", "no error reported"}},
		{"many commands", string(manyEvents), "",
			[]string{"Shell commands the run ran or tried (25):\n(5 earlier commands not shown)\n- no error reported: step 5\n", "- no error reported: step 24\n"}, []string{"step 4\n"}},
		{"failed run", `[{"kind":"tool_call","tool":"Bash","text":"go test ./..."},{"kind":"tool_result","tool":"Bash","text":"FAIL","is_error":true}]`, "failed",
			[]string{"ended with status failed", "- failed or refused: go test ./..."}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HRN_TEST_DELEGATE", "1")
			if tc.status != "" {
				t.Setenv("HRN_TEST_DELEGATE", tc.status)
			}
			t.Setenv("HRN_TEST_DELEGATE_CUSTOM_EVENTS", tc.events)
			text, err := d.Run(t.Context(), input)
			if tc.status != "" {
				if err == nil {
					t.Fatalf("Run = %q, want an error", text)
				}
				text = err.Error()
			} else if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(text, "readonly code analysis") {
				t.Errorf("result does not end with the run's final answer:\n%s", text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("result lacks %q:\n%s", want, text)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(text, absent) {
					t.Errorf("result contains %q:\n%s", absent, text)
				}
			}
		})
	}
}
