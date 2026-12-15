package config

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/tool"
)

func TestMCPNoninteractiveStartup(t *testing.T) {
	s, err := Load(settingsFile(t, `{`+basic+`,"mcp_servers":[{"name":"lab","url":"https://mcp.example.invalid/mcp","tools":["status"],"effect":"read"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	s.DataDir = t.TempDir()
	if app, err := Build(s, nil); app != nil || err == nil || !strings.Contains(err.Error(), "ada chat") {
		t.Fatal("required server should explain interactive login")
	}
	s.MCPServers[0].Optional = true
	app, err := Build(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Tools.Close()
	defer app.Store.Close()
	if strings.Join(app.UnavailableMCP, ",") != "lab" {
		t.Fatal("expected unavailable server diagnostic")
	}
	if _, err := app.Tools.Run(t.Context(), "lab__status", json.RawMessage("{}")); err == nil {
		t.Fatal("optional server should be absent without login")
	}
}

func TestMCPSettingsRequirePlatformURL(t *testing.T) {
	for _, endpoint := range []string{"http://127.0.0.1:8080/mcp", "http://[::1]:8080/mcp", "https://example.invalid/mcp", "https://mcp.example.invalid/other"} {
		if _, err := Load(settingsFile(t, `{`+basic+`,"mcp_servers":[{"name":"lab","url":"`+endpoint+`","tools":["status"],"effect":"read","optional":true}]}`)); err == nil {
			t.Errorf("accepted unsupported platform URL %s", endpoint)
		}
	}
}

func TestOptionalPlatformServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down":
			http.Error(w, "private error body", 503)
			return
		case "/login":
			w.WriteHeader(401)
			return
		case "/denied":
			w.WriteHeader(403)
			return
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(1500 * time.Millisecond):
			}
			return
		case "/broken":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte("invalid"))
			return
		}
		var req struct {
			ID     int
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("missing RPC")
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]string{"protocolVersion": "2025-06-18"}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			if r.URL.Path == "/listdown" {
				w.WriteHeader(502)
				return
			}
			result = map[string]any{"tools": []any{map[string]string{"name": "status"}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "healthy"}}}
		default:
			t.Error("unexpected request")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name, path   string
		optional, ok bool
	}{
		{"before", "/down", true, true}, {"after", "/down", true, true}, {"list", "/listdown", true, true}, {"deadline", "/slow", true, true},
		{"required", "/down", false, false}, {"permission", "/denied", true, false}, {"login", "/login", true, false},
		{"invalid", "/broken", true, false}, {"missing", "/missing", true, false}, {"both", "/healthy", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Load(settingsFile(t, `{`+basic+`,"mcp_servers":[{"name":"a","url":"https://mcp.example.invalid/mcp/a","tools":["status"],"effect":"read"},{"name":"b","url":"https://mcp.example.invalid/mcp/b","tools":["status"],"effect":"read","optional":`+map[bool]string{true: "true", false: "false"}[tc.optional]+`}]}`))
			if err != nil {
				t.Fatal(err)
			}
			s.DataDir = t.TempDir()
			s.MCPServers[0].URL = srv.URL + "/healthy"
			s.MCPServers[1].URL = srv.URL + tc.path
			for i := range s.MCPServers {
				s.MCPServers[i].HTTPClient = srv.Client()
			}
			if tc.name == "missing" {
				s.MCPServers[1].Tools = []string{"other"}
			}
			if tc.name == "before" {
				s.MCPServers[0], s.MCPServers[1] = s.MCPServers[1], s.MCPServers[0]
			}
			app, err := build(s, nil, 500*time.Millisecond)
			if app != nil {
				defer app.Tools.Close()
				defer app.Store.Close()
			}
			if !tc.ok {
				if err == nil || app != nil {
					t.Fatal("expected hard failure")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			out, err := app.Tools.Run(t.Context(), "a__status", json.RawMessage("{}"))
			if err != nil || out != "healthy" {
				t.Fatal("healthy tool unavailable")
			}
			_, err = app.Tools.Run(t.Context(), "b__status", json.RawMessage("{}"))
			if tc.name == "both" {
				if err != nil || len(app.UnavailableMCP) != 0 {
					t.Fatal("available optional server was skipped")
				}
				return
			}
			if err == nil || strings.Join(app.UnavailableMCP, ",") != "b" {
				t.Fatal("wrong optional server state")
			}
		})
	}
}

func TestOptionalServerSettings(t *testing.T) {
	for _, server := range []tool.MCPConfig{
		{Name: "stdio", Command: "unused", Effect: tool.Read, Optional: true},
		{Name: "write", URL: "https://mcp.example.invalid/mcp", Tools: []string{"change"}, Effect: tool.Write, Optional: true},
	} {
		if server.Validate() == nil {
			t.Fatal("optional is only supported for read-only HTTP servers")
		}
	}
}
