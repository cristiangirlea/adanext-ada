package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/tool"
)

func TestMCPServiceDiagnostic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	data := fmt.Sprintf(`{"data_dir":%q,"chat_provider":"fake","providers":[{"name":"fake","kind":"openai","base_url":"http://localhost","model":"fake"}],"mcp_servers":[{"name":"lab","url":"https://mcp.example.invalid/mcp","effect":"read","tools":["status"],"optional":true}]}`, dir)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var log strings.Builder
	if err := run(ctx, []string{"serve", "-config", path}, nil, io.Discard, &log); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if strings.Count(log.String(), "Optional MCP server \"lab\" unavailable.") != 1 {
		t.Fatal("missing or repeated service diagnostic")
	}
}

func TestMCPBrowserSupport(t *testing.T) {
	for _, optional := range []bool{false, true} {
		servers := []tool.MCPConfig{{Name: "lab", URL: "https://mcp.example.invalid/mcp", Tools: []string{"status"}, Effect: tool.Read, Optional: optional}}
		var log strings.Builder
		err := prepareServers(t.Context(), &servers, &log, nil, false, func(context.Context, string, string, func(string) error) (*http.Client, error) {
			t.Fatal("unexpected discovery without browser support")
			return nil, nil
		})
		if optional {
			if err != nil || len(servers) != 0 || !strings.Contains(log.String(), "unavailable") {
				t.Fatal("optional entry not omitted")
			}
		} else if err == nil || !strings.Contains(err.Error(), "Windows") {
			t.Fatal("required entry must explain browser requirements")
		}
	}
}

func TestMCPSignInDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	servers := []tool.MCPConfig{{Name: "lab", URL: "https://mcp.example.invalid/mcp", Tools: []string{"status"}, Effect: tool.Read, Optional: true}}
	started := false
	err := prepareServers(ctx, &servers, io.Discard, nil, true, func(login context.Context, _ string, _ string, _ func(string) error) (*http.Client, error) {
		started = true
		<-login.Done()
		return nil, tool.ErrMCPUnavailable
	})
	if !started || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("sign-in deadline must stop chat")
	}
}

func TestPrepareServers(t *testing.T) {
	for _, tc := range []struct {
		name         string
		optional, ok bool
		err          error
	}{
		{"outage", true, true, tool.ErrMCPUnavailable}, {"required", false, false, tool.ErrMCPUnavailable}, {"declined", true, false, errors.New("declined")}, {"canceled", true, false, context.Canceled}, {"no client", true, false, nil}, {"success", true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servers := []tool.MCPConfig{
				{Name: "opt", URL: "https://mcp.example.invalid/mcp/opt", Tools: []string{"status"}, Effect: tool.Read, Optional: tc.optional},
				{Name: "local", Command: "unused", Effect: tool.Read},
				{Name: "main", URL: "https://mcp.example.invalid/mcp/main", Tools: []string{"status"}, Effect: tool.Read},
			}
			var diagnostics strings.Builder
			err := prepareServers(t.Context(), &servers, &diagnostics, nil, true, func(_ context.Context, url, issuer string, _ func(string) error) (*http.Client, error) {
				if strings.HasSuffix(url, "/opt") && (tc.err != nil || tc.name == "no client") {
					return nil, tc.err
				}
				return &http.Client{}, nil
			})
			if (err == nil) != tc.ok {
				t.Fatal("unexpected startup result")
			}
			if !tc.ok {
				return
			}
			if tc.err == nil && (len(servers) != 3 || diagnostics.Len() != 0) {
				t.Fatal("healthy optional host dropped")
			}
			if tc.err != nil && (len(servers) != 2 || servers[0].Name != "local" || diagnostics.String() != "Optional MCP server \"opt\" unavailable. Its tools are disabled for this session.\n") {
				t.Fatal("expected only the optional unavailable server to be dropped")
			}
			if servers[len(servers)-1].HTTPClient == nil {
				t.Fatal("required client missing")
			}
		})
	}
}
