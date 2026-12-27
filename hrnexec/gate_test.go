package hrnexec

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCommandGateHandshake(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		want     string
		unknown  bool
	}{
		{"ok", "", false},
		{"producer_hello", "", false},
		{"missing_mode", "command gate", false},
		{"changed_backend", "confirm", true},
		{"old", "command gate", false},
		{"wrong_mode", "command gate", false},
		{"wrong_backend", "command gate", false},
		{"unavailable", "command gate", false},
		{"duplicate", "command gate", false},
		{"skills", "command gate", false},
		{"missing_echo", "confirm", true},
		{"false_echo", "confirm", true},
		{"changed_mode", "confirm", true},
		{"ambiguous_echo", "confirm", true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("HRN_TEST_HRN", "gate_"+tc.scenario)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var task Task
			if err := json.Unmarshal([]byte(`{"backend":"fake","mode":"readonly","prompt":"inspect","command_gate":true}`), &task); err != nil {
				t.Fatal(err)
			}
			skills := true
			if tc.scenario == "skills" {
				task.Skills = &skills
			}
			events := 0
			result, err := Run(ctx, Options{HRNPath: os.Args[0]}, task, func(e Event) { events++ })
			if tc.want == "" {
				if err != nil || result.Status != "ok" || events != 1 || result.Unknown {
					t.Fatalf("result=%+v events=%d err=%v", result, events, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || result.Unknown != tc.unknown || events != 0 || (result.RunID == "run1") != tc.unknown {
				t.Fatalf("result=%+v events=%d err=%v", result, events, err)
			}
		})
	}
}

func gatePeer(scenario string) {
	backend := `{"name":"fake","available":true,"modes":["readonly"],"command_gate_modes":["readonly"]}`
	switch scenario {
	case "old":
		backend = `{"name":"fake","available":true,"modes":["readonly"]}`
	case "missing_mode":
		backend = strings.Replace(backend, `"modes":["readonly"]`, `"modes":["auto"]`, 1)
	case "wrong_mode":
		backend = strings.Replace(backend, `"command_gate_modes":["readonly"]`, `"command_gate_modes":["yolo"]`, 1)
	case "wrong_backend":
		backend = strings.Replace(backend, "fake", "other", 1)
	case "unavailable":
		backend = strings.Replace(backend, "true", "false", 1)
	case "duplicate":
		backend += "," + backend
	}
	if scenario == "producer_hello" {
		// Match hrn exec v1, including another backend and additive fields.
		fmt.Println(`{"v":1,"seq":1,"type":"hello","time":"2026-12-26T12:00:00Z","protocol":"v1",` +
			`"hrn":{"version":"0.4.0","revision":"unknown","go":"go1.27.5"},"pid":1234,` +
			`"limits":{"max_input_line":4194304,"max_event_text":262144},` +
			`"backends":[` +
			`{"name":"other","available":false,"detail":"disabled","modes":["auto"],"efforts":[],"sessions":"none",` +
			`"options":["mode"],"approvals":false},` +
			`{"name":"fake","available":true,"detail":"fixture","modes":["readonly","auto"],"efforts":[],"sessions":"none",` +
			`"options":["model","mode","timeout"],"approvals":false,` +
			`"command_gate_modes":["readonly","auto"],"future_capability":true}],"future_metadata":{"revision":2}}`)
	} else {
		fmt.Printf(`{"v":1,"seq":1,"type":"hello","protocol":"v1","backends":[%s]}`+"\n", backend)
	}
	var start struct {
		Attempt string         `json:"attempt_id"`
		Task    map[string]any `json:"task"`
	}
	if json.NewDecoder(os.Stdin).Decode(&start) != nil || start.Task["command_gate"] != true || start.Task["mode"] != "readonly" || start.Task["backend"] != "fake" {
		os.Exit(2)
	}
	requested := `{"backend":"fake","mode":"readonly","command_gate":true}`
	switch scenario {
	case "missing_echo":
		requested = `{"backend":"fake","mode":"readonly"}`
	case "false_echo":
		requested = strings.Replace(requested, "true", "false", 1)
	case "changed_backend":
		requested = strings.Replace(requested, "fake", "other", 1)
	case "changed_mode":
		requested = strings.Replace(requested, "readonly", "yolo", 1)
	case "ambiguous_echo":
		requested = `{"backend":"fake","mode":"readonly","command_gate":false,"command_gate":true}`
	}
	fmt.Printf(`{"v":1,"seq":2,"type":"accepted","run_id":"run1","attempt_id":%q,"requested":%s}`+"\n", start.Attempt, requested)
	fmt.Printf(`{"v":1,"seq":3,"type":"result","run_id":"run1","attempt_id":%q,"result":{"status":"ok","backend":"fake"}}`+"\n", start.Attempt)
}
