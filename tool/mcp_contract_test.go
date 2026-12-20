package tool

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func sampleContract() MCPContract {
	return MCPContract{Description: "Report status.", Unsigned: []string{"count"}, Booleans: []string{"ready"}, Choices: map[string][]string{"state": {"up", "down"}}}
}

func TestMCPContractJSON(t *testing.T) {
	for _, data := range []string{
		`{"contracts":null}`,
		`{"contracts":{"status":{"description":"Read.","unsigned":["count"],"booleans":[],"choices":{},"unknown":true}}}`,
		`{"contracts":{"status":{"description":"Read.","unsigned":["count"],"booleans":[],"choices":{},"unsigned":["old"]}}}`,
		`{"contracts":{"status":{"description":"Read.","unsigned":[],"booleans":[],"choices":{"state":["a"],"state":["b"]}}}}`,
	} {
		var c MCPConfig
		if json.Unmarshal([]byte(data), &c) == nil {
			t.Fatal("expected invalid contract configuration")
		}
	}
}
func TestMCPContractSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*MCPConfig)
	}{
		{"missing", func(c *MCPConfig) { c.Tools = append(c.Tools, "other") }},
		{"extra", func(c *MCPConfig) { c.Contracts["other"] = sampleContract() }},
		{"write", func(c *MCPConfig) { c.Effect = Write }},
		{"command", func(c *MCPConfig) { c.URL = ""; c.Tools = nil; c.Command = "unused" }},
		{"empty", func(c *MCPConfig) { c.Contracts = map[string]MCPContract{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := MCPConfig{Name: "lab", URL: "https://mcp.example.invalid/mcp", Effect: Read, Tools: []string{"status"}, Contracts: map[string]MCPContract{"status": sampleContract()}}
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			tc.change(&cfg)
			if cfg.Validate() == nil {
				t.Fatal("expected invalid contract")
			}
		})
	}
	for _, bad := range []MCPContract{
		{Description: " ", Unsigned: []string{"a"}}, {Description: "Empty."},
		{Description: "Name.", Unsigned: []string{"a b"}},
		{Description: "Repeated.", Unsigned: []string{"n", "n"}},
		{Description: "Conflict.", Unsigned: []string{"n"}, Booleans: []string{"n"}},
		{Description: "Empty choice.", Choices: map[string][]string{"a": {}}},
		{Description: "Repeated choice.", Choices: map[string][]string{"a": {"ok", "ok"}}},
		{Description: "Choice.", Choices: map[string][]string{"a": {" "}}},
	} {
		if bad.validate() == nil {
			t.Fatal("invalid field spec accepted")
		}
	}
}

func TestMCPContractDiscoveryAndResults(t *testing.T) {
	const good = `{"state":"up","count":42,"ready":true}`
	for _, tc := range []struct {
		name, desc, object string
		accept, success    bool
	}{
		{"exact", "Report status.", good, true, true},
		{"changed", "Revised text.", good, false, false},
		{"absent", "", good, false, false},
		{"missing", "Report status.", "", true, false},
		{"empty", "Report status.", "{}", true, false},
		{"unknown", "Report status.", `{"state":"up","count":42,"ready":true,"note":"extra"}`, true, false},
		{"choice", "Report status.", `{"state":"other","count":42,"ready":true}`, true, false},
		{"negative", "Report status.", `{"state":"up","count":-1,"ready":true}`, true, false},
		{"fraction", "Report status.", `{"state":"up","count":0.5,"ready":true}`, true, false},
		{"wrongtype", "Report status.", `{"state":"up","count":42,"ready":"yes"}`, true, false},
		{"duplicate", "Report status.", `{"state":"up","count":42,"count":41,"ready":true}`, true, false},
		{"null", "Report status.", `{"state":"up","count":42,"ready":null}`, true, false},
		{"toolerror", "Report status.", good, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     int
					Method string
					Params struct{ Cursor string }
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("expected request")
					return
				}
				var result string
				switch req.Method {
				case "initialize":
					result = `{"protocolVersion":"2025-06-18"}`
				case "notifications/initialized":
					w.WriteHeader(202)
					return
				case "tools/list":
					if req.Params.Cursor == "" {
						result = `{"tools":[{"name":"unlisted"}],"nextCursor":"two"}`
					} else {
						result = fmt.Sprintf(`{"tools":[{"name":"status","description":%q,"inputSchema":{"type":"object"}}]}`, tc.desc)
					}
				case "tools/call":
					result = `{"content":[{"type":"text","text":"unreviewed note"}]`
					if tc.object != "" {
						result += `,"structuredContent":` + tc.object
					}
					if tc.name == "toolerror" {
						result += `,"isError":true`
					}
					result += "}"
				default:
					t.Error("unexpected request")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result)
			}))
			defer srv.Close()
			reg := new(Registry)
			defer reg.Close()
			cfg := MCPConfig{Name: "lab", URL: srv.URL, Tools: []string{"status"}, Effect: Read, Optional: true, HTTPClient: srv.Client(), Contracts: map[string]MCPContract{"status": sampleContract()}}
			err := reg.AddMCP(t.Context(), cfg)
			if !tc.accept {
				if err == nil || !strings.Contains(err.Error(), "description changed") || strings.Contains(err.Error(), "Revised") || len(reg.Specs()) != 0 {
					t.Fatal("description drift should refuse registration with a safe diagnostic")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(reg.Specs()) != 1 || reg.Specs()[0].Description != "Report status." {
				t.Fatal("wrong registry")
			}
			// Registration takes a snapshot of the approved contract.
			cfg.Contracts["status"].Choices["state"][0] = "later"
			delete(cfg.Contracts, "status")
			value, err := reg.Run(t.Context(), "lab__status", json.RawMessage("{}"))
			if tc.success {
				if err != nil || value != `{"count":42,"ready":true,"state":"up"}` {
					t.Fatal("expected only approved fields in canonical JSON")
				}
			} else if value != "" || err == nil || strings.Contains(err.Error(), "unreviewed") || strings.Contains(err.Error(), "extra") {
				t.Fatal("expected a safe rejection")
			}
		})
	}
}
