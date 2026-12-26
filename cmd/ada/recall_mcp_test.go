package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/cristiangirlea/adanext-ada/memory"
	"strings"
	"testing"
)

func TestRecallMCP(t *testing.T) {
	r, err := memory.OpenRecall(t.TempDir(), memory.BriefScope{User: "a", TenantID: "t", ProjectID: "p", Revision: "r"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	input := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sync","arguments":{"value":"x"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search","arguments":{"value":"q","owner":"b"}}}
`
	var out bytes.Buffer
	err = recallMCP(t.Context(), r, strings.NewReader(input), &out)
	if err != nil || strings.Count(out.String(), "\n") != 4 || strings.Count(out.String(), `"error"`) != 2 || !strings.Contains(out.String(), "readOnlyHint") {
		t.Fatal(err, out.String())
	}
	dec := json.NewDecoder(&out)
	for id := 0; id < 4; id++ {
		var msg struct {
			ID    *int
			Error *struct{ Code int }
		}
		if dec.Decode(&msg) != nil || msg.ID == nil || *msg.ID != id || (id < 2) != (msg.Error == nil) || id >= 2 && msg.Error.Code != -32602 {
			t.Fatal("unexpected response", id)
		}
	}
}

func testLiveMCP(t *testing.T, dir, ref string, revoke func()) {
	t.Helper()
	r, err := memory.OpenRecall(dir, memory.BriefScope{User: "a", TenantID: "org", ProjectID: "repo", Revision: "rev"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	input, send := io.Pipe()
	output, respond := io.Pipe()
	defer send.Close()
	defer output.Close()
	ctx := t.Context()
	go func() { err := recallMCP(ctx, r, input, respond); respond.CloseWithError(err); input.Close() }()
	dec := json.NewDecoder(output)
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	var hello json.RawMessage
	if dec.Decode(&hello) != nil {
		t.Fatal("initialize")
	}
	fmt.Fprintln(send, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	for i, pair := range [][2]string{{"search", "quartz"}, {"open", ref}, {"digest", ""}, {"open", ref}, {"search", "quartz"}, {"digest", ""}} {
		if i == 3 {
			revoke()
		}
		fmt.Fprintf(send, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":{"value":%q}}}`+"\n", i+1, pair[0], pair[1])
		var msg struct {
			ID     int
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if dec.Decode(&msg) != nil || msg.ID != i+1 || len(msg.Result.Content) != 1 || msg.Result.IsError != (i >= 3) || strings.Contains(msg.Result.Content[0].Text, "survives") != (i < 3) {
			t.Fatal(i, msg)
		}
	}
}
