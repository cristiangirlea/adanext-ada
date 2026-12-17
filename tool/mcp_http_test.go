package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPHTTPSettings(t *testing.T) {
	cfg := MCPConfig{Name: "lab", URL: "https://mcp.example.invalid/mcp", Effect: Read, Tools: []string{"echo"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*MCPConfig){
		func(c *MCPConfig) { c.Command = "stdio" },
		func(c *MCPConfig) { c.URL = "http://example.invalid/mcp" },
		func(c *MCPConfig) { c.URL += "?a=b" },
		func(c *MCPConfig) { c.Env = map[string]string{"X": "Y"} },
		func(c *MCPConfig) { c.Tools = nil },
		func(c *MCPConfig) { c.Tools = []string{"echo", "echo"} },
		func(c *MCPConfig) { c.Tools = []string{" "} },
		func(c *MCPConfig) { c.Args = []string{"unused"} },
	} {
		bad := cfg
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal("invalid HTTP config accepted")
		}
	}
	var r Registry
	if r.AddMCP(t.Context(), cfg) == nil {
		t.Fatal("wanted missing sign-in")
	}
}

func TestMCPHTTPDiscoveryAndCall(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("SSE=%v", stream), func(t *testing.T) {
			var closed, calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "DELETE" {
					if r.Header.Get("Mcp-Session-Id") == "fixture" {
						closed.Add(1)
					}
					w.WriteHeader(202)
					return
				}
				var req mcpRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("expected request")
					return
				}
				if req.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") != "fixture" || r.Header.Get("MCP-Protocol-Version") != mcpVersion) {
					t.Error("missing session or version")
				}
				if r.Method != "POST" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
					t.Error("request headers")
				}
				var result any
				switch req.Method {
				case "initialize":
					if req.Params.(map[string]any)["protocolVersion"] != mcpVersion {
						t.Error("wrong protocol")
					}
					w.Header().Set("Mcp-Session-Id", "fixture")
					result = map[string]string{"protocolVersion": mcpVersion}
				case "notifications/initialized":
					w.WriteHeader(202)
					return
				case "tools/list":
					if req.Params.(map[string]any)["cursor"] == "next" {
						result = map[string]any{"tools": []any{map[string]string{"name": "echo"}}}
					} else {
						result = map[string]any{"tools": []any{map[string]string{"name": "other"}}, "nextCursor": "next"}
					}
				case "tools/call":
					calls.Add(1)
					if req.Params.(map[string]any)["name"] != "echo" {
						t.Error("wrong tool")
					}
					result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "confirmed"}}}
				default:
					t.Error("unexpected method")
					return
				}
				data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
				if stream {
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					fmt.Fprintf(w, ": keepalive\r\n\r\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\r\n\r\nevent: message\r\ndata: %s\r\n\r\n", data)
				} else {
					w.Header().Set("Content-Type", "application/json")
					w.Write(data)
				}
			}))
			defer server.Close()
			cfg := MCPConfig{Name: "lab", URL: server.URL + "/mcp", Tools: []string{"echo"}, Effect: Read, HTTPClient: server.Client()}
			var r Registry
			if e := r.AddMCP(t.Context(), cfg); e != nil {
				t.Fatal(e)
			}
			if s := r.Specs(); len(s) != 1 || s[0].Name != "lab__echo" {
				t.Fatal("incorrect discovery")
			}
			if _, err := r.Run(t.Context(), "lab__other", json.RawMessage("{}")); err == nil {
				t.Error("unexpected tool")
			}
			if got, e := r.Run(t.Context(), "lab__echo", json.RawMessage("{}")); e != nil || got != "confirmed" {
				t.Fatalf("call: %v %q", e, got)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || closed.Load() != 1 {
				t.Error("call count or teardown")
			}
		})
	}
}

func TestMCPHTTPFailures(t *testing.T) {
	for _, status := range []int{200, 302, 401, 403, 500} {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Location", "/new")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":888,"error":{"code":-1,"message":"private-detail"}}`)
		}))
		cfg := MCPConfig{Name: "lab", URL: srv.URL, Tools: []string{"echo"}, Effect: Read, HTTPClient: srv.Client()}
		var r Registry
		e := r.AddMCP(t.Context(), cfg)
		srv.Close()
		if e == nil || strings.Contains(e.Error(), "private-detail") || hits.Load() != 1 || len(r.Specs()) != 0 {
			t.Errorf("status %d: %v (%d attempts)", status, e, hits.Load())
		}
	}
}

func TestMCPHTTPCancel(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-done }))
	defer srv.Close()
	defer close(done)
	cfg := MCPConfig{Name: "lab", URL: srv.URL, Tools: []string{"echo"}, Effect: Read, HTTPClient: srv.Client()}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var r Registry
	if e := r.AddMCP(ctx, cfg); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", e)
	}
}

func TestMCPNotificationAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"unexpectedStatus", 200, `{"jsonrpc":"2.0","error":{"code":-32602,"message":"invalid"}}`},
		{"nonEmpty", 202, `{}`}, {"noContent", 204, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var listed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req mcpRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("missing request")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch req.Method {
				case "initialize":
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"protocolVersion": mcpVersion}})
				case "notifications/initialized":
					w.WriteHeader(tc.status)
					if tc.body != "" {
						fmt.Fprint(w, tc.body)
					}
				case "tools/list":
					listed.Store(true)
				}
			}))
			defer srv.Close()
			reg := new(Registry)
			defer reg.Close()
			cfg := MCPConfig{Name: "lab", URL: srv.URL, Tools: []string{"echo"}, Effect: Read, HTTPClient: srv.Client()}
			err := reg.AddMCP(t.Context(), cfg)
			if err == nil || !strings.Contains(err.Error(), "notification acknowledgement") || listed.Load() {
				t.Fatal("invalid acknowledgement must stop before discovery")
			}
		})
	}
}
