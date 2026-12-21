package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func desktopSettings(t *testing.T, dir string, desktop map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"data_dir":      dir,
		"chat_provider": "local",
		"providers":     []map[string]any{{"name": "local", "kind": "openai", "base_url": "http://127.0.0.1:1", "model": "unused"}},
		"desktop":       desktop,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDesktopLinkSignsInToServe(t *testing.T) {
	dir := t.TempDir()
	config := desktopSettings(t, dir, map[string]any{"enabled": true, "listen": "127.0.0.1:0"})
	link := func() (string, error) {
		var out strings.Builder
		err := run(t.Context(), []string{"desktop", "-config", config}, nil, &out, io.Discard)
		return strings.TrimSpace(out.String()), err
	}
	if address, err := link(); err == nil || address != "" || !strings.Contains(err.Error(), "ada serve") {
		t.Fatal("link without a server", address, err)
	}
	if err := run(t.Context(), []string{"profile", "-config", config, "add", "likes tea"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"serve", "-config", config}, nil, io.Discard, io.Discard) }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}
	}
	defer stop()

	var address string
	for deadline := time.Now().Add(20 * time.Second); address == ""; time.Sleep(20 * time.Millisecond) {
		var err error
		if address, err = link(); err != nil && time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	base, code, ok := strings.Cut(address, "/#")
	parsed, err := url.Parse(base)
	if !ok || err != nil || parsed.Hostname() != "127.0.0.1" {
		t.Fatal("unexpected link", base, err)
	}
	// A second server on the same data must not replace the running one's link.
	if err := run(t.Context(), []string{"serve", "-config", config}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("two servers on one data directory")
	}
	if again, err := link(); err != nil || again != address {
		t.Fatal("the refused server changed the link", err)
	}

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	req, err := http.NewRequest("POST", base+"/api/sign-in", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", base)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var session struct{ Token string }
	err = json.NewDecoder(resp.Body).Decode(&session)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status, err)
	}
	if req, err = http.NewRequest("GET", base+"/api/facts", nil); err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+session.Token)
	if resp, err = client.Do(req); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "likes tea") {
		t.Fatal(resp.Status, string(body), err)
	}
	stop()
	if address, err := link(); err == nil {
		t.Fatal("link after the server stopped", address)
	}
}

func TestDesktopIsOffUnlessEnabled(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		config := desktopSettings(t, t.TempDir(), map[string]any{"enabled": enabled, "listen": "127.0.0.1:0"})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var log strings.Builder
		if err := run(ctx, []string{"serve", "-config", config}, nil, io.Discard, &log); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if strings.Contains(log.String(), "desktop ready on http://127.0.0.1:") != enabled {
			t.Fatalf("enabled=%v: %s", enabled, log.String())
		}
	}
}
