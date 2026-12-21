package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/tool"
)

func TestMCPBrowserLogin(t *testing.T) {
	for _, path := range []string{"/mcp", "/mcp/health"} {
		t.Run(path, func(t *testing.T) { checkLogin(t, path, "success") })
	}
}
func TestMCPLoginFailure(t *testing.T) {
	for _, mode := range []string{"no-scope", "cancel"} {
		t.Run(mode, func(t *testing.T) { checkLogin(t, "/mcp/health", mode) })
	}
}

func checkLogin(t *testing.T, path, mode string) {
	metadata := "/.well-known/oauth-protected-resource"
	if path != "/mcp" {
		metadata += path
	}
	var issuer, endpoint string
	challenge := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case metadata:
			json.NewEncoder(w).Encode(map[string]any{"resource": endpoint, "authorization_servers": []string{issuer}})
		case "/realms/mcp/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/protocol/openid-connect/auth", "token_endpoint": issuer + "/protocol/openid-connect/token", "response_modes_supported": []string{"form_post"}, "code_challenge_methods_supported": []string{"S256"}})
		case "/realms/mcp/protocol/openid-connect/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				return
			}
			digest := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(digest[:]) != <-challenge || r.PostForm.Get("resource") != endpoint || r.PostForm.Get("client_id") != "mcp-clients" {
				t.Error("wrong proof or resource")
			}
			if mode == "no-scope" {
				fmt.Fprint(w, `{"token_type":"Bearer","access_token":"synthetic","scope":"openid"}`)
				return
			}
			fmt.Fprint(w, `{"token_type":"Bearer","access_token":"synthetic","scope":"mcp"}`)
		case path:
			if r.Header.Get("Authorization") != "Bearer synthetic" {
				t.Error("missing sign-in")
			}
			w.WriteHeader(204)
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer server.Close()
	issuer = server.URL + "/realms/mcp"
	endpoint = server.URL + path
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	open := func(start string) error {
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, e := c.Get(start)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		at, e := res.Location()
		if e != nil {
			return e
		}
		q := at.Query()
		if q.Get("scope") != "mcp" || q.Get("response_mode") != "form_post" || q.Get("code_challenge_method") != "S256" || q.Get("resource") != endpoint || q.Get("state") == "" {
			return fmt.Errorf("wrong authorization fields")
		}
		if mode == "cancel" {
			cancel()
			return nil
		}
		challenge <- q.Get("code_challenge")
		resp, e := c.PostForm(q.Get("redirect_uri"), url.Values{"code": {"fixture"}, "state": {q.Get("state")}, "iss": {issuer}})
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("form callback failed")
		}
		return nil
	}
	hc, e := mcpSignIn(ctx, endpoint, issuer, open)
	if mode == "cancel" {
		if hc != nil || !errors.Is(e, context.Canceled) {
			t.Fatal("expected canceled login")
		}
		return
	}
	if mode == "no-scope" {
		if hc != nil || e == nil || !strings.Contains(e.Error(), "did not grant mcp") {
			t.Fatal("expected missing scope")
		}
		return
	}
	if e != nil {
		t.Fatal(e)
	}
	res, e := hc.Post(endpoint, "application/json", strings.NewReader("{}"))
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if _, e := hc.Get(server.URL + "/other"); e == nil {
		t.Fatal("client must be bound to the protected endpoint")
	}
}

func TestMCPPlatformIssuer(t *testing.T) {
	if got, err := tool.PlatformIssuer("https://mcp.example.invalid/mcp/service-health"); err != nil || got != "https://auth.example.invalid/realms/mcp" {
		t.Error("missing server path")
	}
	for _, suffix := range []string{"/", "/Server", "/one/two", "/one?query", "/one#fragment"} {
		if _, err := tool.PlatformIssuer("https://mcp.example.invalid/mcp" + suffix); err == nil {
			t.Error("expected invalid path")
		}
	}
	if got, err := tool.PlatformIssuer("https://mcp.example.invalid/mcp"); err != nil || got != "https://auth.example.invalid/realms/mcp" {
		t.Fatalf("issuer: %q, %v", got, err)
	}
	for _, u := range []string{"http://mcp.example.invalid/mcp", "https://example.invalid/mcp", "https://mcp.example.invalid/else", "https://mcp.example.invalid/mcp?q=q"} {
		if _, err := tool.PlatformIssuer(u); err == nil {
			t.Error("invalid endpoint accepted")
		}
	}
}

func TestMCPMetadataSingleDocument(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		valid       bool
	}{
		{"exact", `{"value":1} `, true},
		{"second", `{"value":1} {"value":2}`, false},
		{"oversize", `{"value":1}` + strings.Repeat(" ", 1<<20), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, tc.reply) }))
			defer srv.Close()
			var dst struct{ Value int }
			err := mcpReadJSON(t.Context(), srv.URL, nil, &dst)
			if (err == nil) != tc.valid {
				t.Fatal("expected exactly one bounded object")
			}
		})
	}
}

func TestMCPOptionalMetadataBodyTimeout(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"resource":`)
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	servers := []tool.MCPConfig{
		{Name: "opt", URL: "https://mcp.example.invalid/mcp/opt", Tools: []string{"status"}, Effect: tool.Read, Optional: true},
		{Name: "main", URL: "https://mcp.example.invalid/mcp/main", Tools: []string{"status"}, Effect: tool.Read},
	}
	var log strings.Builder
	err := prepareServers(t.Context(), &servers, &log, nil, true, func(ctx context.Context, endpoint, _ string, _ func(string) error) (*http.Client, error) {
		if strings.HasSuffix(endpoint, "/opt") {
			c := mcpClient()
			c.Timeout = 500 * time.Millisecond
			return nil, readMCPJSONWithClient(ctx, c, srv.URL, nil, new(any))
		}
		return &http.Client{}, nil
	})
	select {
	case <-started:
	default:
		t.Fatal("expected response body before timeout")
	}
	if err != nil || len(servers) != 1 || servers[0].Name != "main" || !strings.Contains(log.String(), "unavailable") {
		t.Fatal("optional timeout stopped startup")
	}
}

func TestMCPBrowserGetsNoKeys(t *testing.T) {
	t.Setenv("ADA_TEST_BROWSER_KEY", "not-for-the-browser")
	t.Setenv("PATH", "ada-test-path")
	t.Setenv("USERNAME", "ada-test-user")
	// A provider key may be kept under a name the allowlist holds.
	t.Setenv("LANG", "ada-test-provider-key")
	cmd, err := browserCommand("http://127.0.0.1:1/start", []string{"LANG"})
	if err != nil {
		t.Fatal(err)
	}
	// Environ is what the program would start with: all of Ada's when Env is unset.
	got := map[string]string{}
	for _, entry := range cmd.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		got[strings.ToUpper(name)] = value
	}
	if got["PATH"] != "ada-test-path" || got["USERNAME"] != "ada-test-user" {
		t.Errorf("the browser lacks the system or logon variables")
	}
	for _, name := range []string{"ADA_TEST_BROWSER_KEY", "LANG"} {
		if _, ok := got[name]; ok {
			t.Errorf("the browser got %s", name)
		}
	}
}

// A name the browser gets must be one no channel may keep its token under.
func TestMCPBrowserNamesAreReserved(t *testing.T) {
	for _, name := range browserEnv {
		if !childenv.Reserved(name) {
			t.Errorf("%s reaches the browser but a channel may name it as its secret", name)
		}
	}
}
