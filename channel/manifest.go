// Package channel hosts Ada's stdio channel plugins.
package channel

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/internal/egress"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/memory"
)

// ProxyEnv is the variable through which a plugin gets the proxy Ada runs for it.
const ProxyEnv = "ADA_CHANNEL_PROXY"

type Settings struct {
	Name    string   `json:"name"`
	Path    string   `json:"path"`
	Enabled bool     `json:"enabled"`
	Allow   []string `json:"allow"`
	Groups  bool     `json:"groups"`
	// Egress runs the plugin through a proxy that reaches only its manifest's hosts: Ada's own
	// (ada) or the gate's (gate). Empty lets it connect directly.
	Egress string `json:"egress"`
}

var channelName = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (s Settings) Validate() error {
	if !channelName.MatchString(s.Name) || !filepath.IsLocal(s.Name) || s.Name == "cli" {
		return fmt.Errorf("invalid or reserved channel name %q", s.Name)
	}
	if s.Path == "" {
		return fmt.Errorf("channel %s requires a binary path", s.Name)
	}
	if s.Egress != "" && s.Egress != isolation.EgressAda && s.Egress != isolation.EgressGate {
		return fmt.Errorf("channel %s: egress must be empty, %s or %s", s.Name, isolation.EgressAda, isolation.EgressGate)
	}
	for _, id := range s.Allow {
		if !memory.ValidIdentity(id) {
			return fmt.Errorf("channel %s: invalid allowed sender", s.Name)
		}
	}
	return nil
}

type Manifest struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	SecretEnv string   `json:"secret_env"`
	Hosts     []string `json:"hosts"`
}

func (s Settings) Manifest() (Manifest, error) {
	var m Manifest
	f, err := os.Open(filepath.Join(filepath.Dir(s.Path), "channel.json"))
	if err != nil {
		return m, fmt.Errorf("open channel.json: %w", err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("decode channel.json: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return m, fmt.Errorf("channel.json must contain one object")
	}
	if m.Name != s.Name {
		return m, fmt.Errorf("channel.json names %q, expected %q", m.Name, s.Name)
	}
	if m.SecretEnv != "" && !envName.MatchString(m.SecretEnv) {
		return m, fmt.Errorf("invalid secret_env in channel.json")
	}
	// A chat plugin has no use for hrn's tokens or token files, so no manifest may claim an hrn variable.
	if prefix := m.SecretEnv[:min(len(m.SecretEnv), 4)]; prefix == "HRN_" || runtime.GOOS == "windows" && strings.EqualFold(prefix, "HRN_") {
		return m, fmt.Errorf("secret_env in channel.json names an hrn credential, which a plugin never receives")
	}
	// Ada sets the proxy itself: as a secret, the user's environment would choose it.
	if sameSecret(m.SecretEnv, ProxyEnv) {
		return m, fmt.Errorf("secret_env in channel.json names %s, which Ada sets itself", ProxyEnv)
	}
	// A name other programs receive would hand them this plugin's token as well.
	if m.SecretEnv != "" && childenv.Reserved(m.SecretEnv) {
		return m, fmt.Errorf("secret_env in channel.json names a variable Ada passes to other programs")
	}
	// The hosts are what a network limit would let the plugin reach: one that matches too much is refused now.
	for _, h := range m.Hosts {
		if err := egress.Check(h); err != nil {
			return m, fmt.Errorf("hosts in channel.json: %w", err)
		}
	}
	return m, nil
}

func (m Manifest) environment(excluded []string) ([]string, error) {
	blocked := func(name string) bool {
		return slices.ContainsFunc(excluded, func(k string) bool { return k == name || runtime.GOOS == "windows" && strings.EqualFold(k, name) })
	}
	if m.SecretEnv != "" && blocked(m.SecretEnv) || runtime.GOOS == "windows" && blocked("SYSTEMROOT") {
		return nil, fmt.Errorf("channel environment conflicts with a provider key setting")
	}
	names := childenv.System
	if m.SecretEnv != "" {
		names = append(slices.Clone(names), m.SecretEnv)
	}
	return childenv.Build(names, excluded)
}
