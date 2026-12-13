package main

import (
	"context"
	"errors"
	"github.com/cristiangirlea/adanext-ada/tool"
	"net/http"
	"strings"
	"testing"
)

func TestPrepareServers(t *testing.T) {
	for _, tc := range []struct {
		name         string
		optional, ok bool
		err          error
	}{
		{"outage", true, true, tool.ErrMCPUnavailable}, {"required", false, false, tool.ErrMCPUnavailable}, {"declined", true, false, errors.New("declined")}, {"canceled", true, false, context.Canceled}, {"success", true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servers := []tool.MCPConfig{
				{Name: "opt", URL: "https://mcp.example.invalid/mcp/opt", Tools: []string{"status"}, Effect: tool.Read, Optional: tc.optional},
				{Name: "local", Command: "unused", Effect: tool.Read},
				{Name: "main", URL: "https://mcp.example.invalid/mcp/main", Tools: []string{"status"}, Effect: tool.Read},
			}
			var diagnostics strings.Builder
			err := prepareServers(t.Context(), &servers, &diagnostics, func(_ context.Context, url, issuer string, _ func(string) error) (*http.Client, error) {
				if strings.HasSuffix(url, "/opt") && tc.err != nil {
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
