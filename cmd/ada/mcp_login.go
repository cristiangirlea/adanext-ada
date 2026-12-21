package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/tool"
)

func mcpRandom() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("system entropy unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func mcpClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func mcpReadJSON(ctx context.Context, address string, form url.Values, dst any) error {
	return readMCPJSONWithClient(ctx, mcpClient(), address, form, dst)
}
func readMCPJSONWithClient(ctx context.Context, client *http.Client, address string, form url.Values, dst any) error {
	var body io.Reader
	method := "GET"
	if form != nil {
		method = "POST"
		body = strings.NewReader(form.Encode())
	}
	req, e := http.NewRequestWithContext(ctx, method, address, body)
	if e != nil {
		return errors.New("invalid endpoint")
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, e := client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return tool.MCPConnectionError(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return tool.MCPStatusError(resp.StatusCode)
	}
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return tool.MCPConnectionError(err)
	}
	if len(raw) > maxResponse || json.Unmarshal(raw, dst) != nil {
		return errors.New("invalid metadata or response")
	}
	return nil
}

func reportUnavailableMCP(w io.Writer, name string) {
	fmt.Fprintf(w, "Optional MCP server %q unavailable. Its tools are disabled for this session.\n", terminalField(name))
}

// browserEnv are the names Windows sets for every logon; a browser this starts keeps them for
// the programs the user opens from it later.
var browserEnv = []string{
	"USERNAME", "USERDOMAIN", "COMPUTERNAME", "HOMEDRIVE", "HOMEPATH", "PUBLIC", "ALLUSERSPROFILE", "PROGRAMDATA",
	"PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432", "COMMONPROGRAMFILES", "COMMONPROGRAMFILES(X86)", "COMMONPROGRAMW6432",
	"OS", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS",
}

// browserCommand opens start in the user's default browser on Windows.
func browserCommand(start string, without []string) (*exec.Cmd, error) {
	program := filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe")
	cmd := exec.Command(program, "url.dll,FileProtocolHandler", start)
	// The browser inherits what this program gets, so no key or token goes along.
	env, err := childenv.Build(slices.Concat(childenv.System, browserEnv), without)
	if err != nil {
		return nil, err
	}
	cmd.Env = env
	return cmd, nil
}

func signInChatServers(ctx context.Context, servers *[]tool.MCPConfig, diagnostics io.Writer, without []string) error {
	return prepareServers(ctx, servers, diagnostics, without, runtime.GOOS == "windows", mcpSignIn)
}

func prepareServers(ctx context.Context, servers *[]tool.MCPConfig, diagnostics io.Writer, without []string, browserSupported bool, signIn func(context.Context, string, string, func(string) error) (*http.Client, error)) error {
	ready := make([]tool.MCPConfig, 0, len(*servers))
	for _, cfg := range *servers {
		if err := cfg.Validate(); err != nil {
			return err
		}
		if cfg.URL == "" {
			ready = append(ready, cfg)
			continue
		}
		issuer, err := tool.PlatformIssuer(cfg.URL)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !browserSupported {
			if cfg.Optional {
				reportUnavailableMCP(diagnostics, cfg.Name)
				continue
			}
			return errors.New("platform browser sign-in currently requires Windows")
		}
		open := func(start string) error {
			// Only the disposable loopback start address reaches the command line.
			cmd, err := browserCommand(start, without)
			if err != nil || cmd.Start() != nil {
				return errors.New("could not open default browser")
			}
			go cmd.Wait()
			fmt.Fprintln(diagnostics, "Complete platform sign-in in your browser.")
			return nil
		}
		login, stop := signal.NotifyContext(ctx, os.Interrupt)
		bounded, cancel := context.WithTimeout(login, 10*time.Minute)
		cfg.HTTPClient, err = signIn(bounded, cfg.URL, issuer, open)
		canceled := bounded.Err()
		cancel()
		stop()
		if canceled != nil {
			return canceled
		}
		if err != nil {
			if cfg.Optional && errors.Is(err, tool.ErrMCPUnavailable) {
				reportUnavailableMCP(diagnostics, cfg.Name)
				continue
			}
			return err
		}
		if cfg.HTTPClient == nil {
			return errors.New("platform sign-in returned no HTTP client")
		}
		ready = append(ready, cfg)
	}
	*servers = ready
	return nil
}

type mcpBearer func(*http.Request) (*http.Response, error)

func (f mcpBearer) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mcpSignIn(ctx context.Context, endpoint, issuer string, open func(string) error) (*http.Client, error) {
	var prm struct {
		Resource string
		Servers  []string `json:"authorization_servers"`
	}
	resource, err := url.Parse(endpoint)
	if err != nil {
		return nil, errors.New("invalid endpoint")
	}
	metadata := resource.Scheme + "://" + resource.Host + "/.well-known/oauth-protected-resource"
	if resource.Path != "/mcp" {
		metadata += resource.Path
	}
	if err := mcpReadJSON(ctx, metadata, nil, &prm); err != nil {
		return nil, err
	}
	if prm.Resource != endpoint || !slices.Equal(prm.Servers, []string{issuer}) {
		return nil, errors.New("platform metadata does not match endpoint and issuer")
	}
	var doc struct {
		Issuer     string
		Auth       string   `json:"authorization_endpoint"`
		Token      string   `json:"token_endpoint"`
		Modes      []string `json:"response_modes_supported"`
		Challenges []string `json:"code_challenge_methods_supported"`
	}
	if err := mcpReadJSON(ctx, issuer+"/.well-known/openid-configuration", nil, &doc); err != nil {
		return nil, fmt.Errorf("issuer discovery: %v", err)
	}
	if doc.Issuer != issuer || doc.Auth != issuer+"/protocol/openid-connect/auth" || doc.Token != issuer+"/protocol/openid-connect/token" {
		return nil, errors.New("unexpected issuer endpoints")
	}
	if !slices.Contains(doc.Modes, "form_post") || !slices.Contains(doc.Challenges, "S256") {
		return nil, errors.New("required sign-in capabilities missing")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("loopback unavailable")
	}
	defer ln.Close()
	host := ln.Addr().String()
	origin := "http://" + host
	callback := origin + "/callback"
	state, verifier := mcpRandom(), mcpRandom()
	hash := sha256.Sum256([]byte(verifier))
	qs := url.Values{
		"client_id": {"mcp-clients"}, "redirect_uri": {callback},
		"response_type": {"code"}, "response_mode": {"form_post"},
		"state": {state}, "resource": {endpoint}, "scope": {"mcp"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(hash[:])},
		"code_challenge_method": {"S256"},
	}
	code := make(chan string, 1)
	loginPath := "/start"
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if r.Host != host || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		if r.Method == "GET" && r.URL.Path == loginPath {
			http.Redirect(w, r, doc.Auth+"?"+qs.Encode(), http.StatusFound)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		if r.ParseForm() != nil || r.PostForm.Get("state") != state || r.PostForm.Get("iss") != issuer {
			http.Error(w, "Invalid sign-in callback", 400)
			return
		}
		value := r.PostForm.Get("code")
		if value == "" {
			fmt.Fprintln(w, "Sign-in declined.")
		} else {
			fmt.Fprintln(w, "Sign-in received. You may close this tab and return to Ada.")
		}
		select {
		case code <- value:
		default:
		}
	}
	srv := http.Server{Handler: http.HandlerFunc(handler), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go srv.Serve(ln)
	defer srv.Close()
	if err := open(origin + loginPath); err != nil {
		return nil, err
	}
	var auth string
	select {
	case auth = <-code:
	case <-ctx.Done():
		return nil, fmt.Errorf("browser sign-in: %w", ctx.Err())
	}
	if auth == "" {
		return nil, errors.New("browser sign-in declined")
	}
	values := url.Values{
		"client_id": {"mcp-clients"}, "redirect_uri": {callback},
		"grant_type": {"authorization_code"}, "code": {auth},
		"code_verifier": {verifier}, "resource": {endpoint},
	}
	var result struct {
		Access string `json:"access_token"`
		Kind   string `json:"token_type"`
		Scope  string
	}
	if err := mcpReadJSON(ctx, doc.Token, values, &result); err != nil {
		return nil, fmt.Errorf("code exchange: %v", err)
	}
	if result.Access == "" || !strings.EqualFold(result.Kind, "bearer") {
		return nil, errors.New("no bearer returned")
	}
	if !slices.Contains(strings.Fields(result.Scope), "mcp") {
		return nil, errors.New("sign-in did not grant mcp")
	}
	// This client is kept in memory and can only call this exact resource.
	hc := mcpClient()
	hc.Timeout = 0
	hc.Transport = mcpBearer(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != endpoint || (req.Host != "" && req.Host != req.URL.Host) {
			return nil, errors.New("unexpected MCP destination")
		}
		copy := req.Clone(req.Context())
		copy.Header.Set("Authorization", "Bearer "+result.Access)
		return http.DefaultTransport.RoundTrip(copy)
	})
	return hc, nil
}
