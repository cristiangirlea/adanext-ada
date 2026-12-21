package config

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

const basic = `"providers":[{"name":"local","kind":"openai","base_url":"http://localhost","model":"model"}],"chat_provider":"local"`

func TestLoadRefusesInvalidSettings(t *testing.T) {
	for _, tc := range []struct{ settings, want string }{
		{`{` + basic + `,"other":true}`, "unknown field"},
		{`{` + basic + `,"hrn":{"backend":"codex","skills":true}}`, "hrn.skills"},
		{`{` + basic + `,"hrn":{"mode":"write"}}`, "hrn.mode"},
		{`{}`, "chat_provider"},
		{`{` + basic + `,"hrn":{"mode":"yolo"}}`, "hrn.mode must be readonly or auto"},
		{`{` + basic + `,"hrn":{"backend":"api"}}`, "allow_metered"},
		{`{` + basic + `,"workspace_roots":["."]}`, "hrn.backend is required"},
		{`{"providers":[{"name":"duplicate"},{"name":"duplicate"}],"chat_provider":"local"}`, "duplicate"},
		{`{` + basic + `,"mcp_servers":[{"name":"writes","command":"must not run","effect":"delegate"}]}`, "must declare effect read or write"},
		{`{` + basic + `,"budget":{"timeout":"tomorrow"}}`, "budget.timeout"},
		{`{` + basic + `,"budget":{"unexpected":1}}`, "unknown field"},
		{`{` + basic + `,"desktop":{"listen":"0.0.0.0:8095"}}`, "desktop.allow_network"},
		{`{` + basic + `,"desktop":{"enabled":true,"token":"x"}}`, "unknown field"},
		{`{` + basic + `} {}`, "settings"},
		{`{` + basic + `,"exec":{"policy":"policy.json"}}`, "exec.policy must be an absolute path"},
		{`{` + basic + `,"exec":{"shell":"bash"}}`, "unknown field"},
		{`{` + basic + `,"isolation":{"mode":"container"}}`, "isolation.image is required"},
		{`{` + basic + `,"isolation":{"mode":"container","image":"alpine","network":"host"}}`, "unknown field"},
		{`{"providers":[{"name":"local","api_key_env":"LANG"}],"chat_provider":"local"}`, "api_key_env"},
		{`{"providers":[{"name":"local","api_key_env":"xdg_state_home"}],"chat_provider":"local"}`, "api_key_env"},
	} {
		if _, err := Load(settingsFile(t, tc.settings)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Load(%q) = %v, want %q", tc.settings, err, tc.want)
		}
	}
}

// A key under a name of its own loads; one under a name other programs always get is refused
// without the error showing the key.
func TestLoadProviderKeyNames(t *testing.T) {
	for _, name := range []string{"ANTHROPIC_API_KEY", "ADA_KEY", "HRN_KEY", "DOCKER_HOST"} {
		if _, err := Load(settingsFile(t, `{"providers":[{"name":"local","api_key_env":"`+name+`"}],"chat_provider":"local"}`)); err != nil {
			t.Errorf("api_key_env %s: %v", name, err)
		}
	}
	const sentinel = "not-a-real-key-7f3a"
	t.Setenv("XDG_STATE_HOME", sentinel)
	_, err := Load(settingsFile(t, `{"providers":[{"name":"local","api_key_env":"XDG_STATE_HOME"}],"chat_provider":"local"}`))
	if err == nil || !strings.Contains(err.Error(), "api_key_env") || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("Load = %v", err)
	}
}

// User mode needs an account, a work folder and a named policy.
func TestLoadUserIsolation(t *testing.T) {
	abs, err := filepath.Abs("x")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(abs)
	user := `"isolation":{"mode":"user","account":"ada-work","work":` + string(raw) + `}`
	cases := map[string]string{
		`{` + basic + `,"isolation":{"mode":"user"}}`: "isolation.account must name",
		`{` + basic + `,` + user + `}`:                "exec.policy is required with isolation.mode user",
	}
	// The launcher is Ada's own program, never a setting.
	cases[`{`+basic+`,"isolation":{"mode":"user","account":"ada-work","work":`+string(raw)+`,"launcher":`+string(raw)+`},"exec":{"policy":`+string(raw)+`}}`] = "unknown field"
	if s, err := Load(settingsFile(t, `{`+basic+`,`+user+`,"exec":{"policy":`+string(raw)+`}}`)); err != nil || s.Isolation.Account != "ada-work" || s.Isolation.Work != abs {
		t.Fatalf("Load = %+v, %v", s.Isolation, err)
	}
	for settings, want := range cases {
		if _, err := Load(settingsFile(t, settings)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Load(%q) = %v, want %q", settings, err, want)
		}
	}
}

func TestLoadExecSettings(t *testing.T) {
	policy, err := filepath.Abs("policy.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(policy)
	s, err := Load(settingsFile(t, `{`+basic+`,"exec":{"path":"gate","policy":`+string(raw)+`}}`))
	if err != nil || s.Exec.Path != "gate" || s.Exec.Policy != policy {
		t.Fatalf("Load = %+v, %v", s.Exec, err)
	}
}

func TestLoadAllowsExplicitMeteredHRN(t *testing.T) {
	s, err := Load(settingsFile(t, `{`+basic+`,"hrn":{"backend":"api"},"allow_metered":true}`))
	if err != nil || s.HRN.Backend != "api" {
		t.Fatalf("Load = %+v, %v", s.HRN, err)
	}
}

func TestDelegateSkillSetting(t *testing.T) {
	for _, skills := range []bool{false, true} {
		root := t.TempDir()
		hrn, _ := json.Marshal(map[string]any{"backend": "claude", "path": os.Args[0], "skills": skills})
		roots, _ := json.Marshal([]string{root})
		data, _ := json.Marshal(t.TempDir())
		s, err := Load(settingsFile(t, `{`+basic+`,"workspace_roots":`+string(roots)+`,"data_dir":`+string(data)+`,"learning":{"skills":true},"hrn":`+string(hrn)+`}`))
		if err != nil || !s.Learning.Skills {
			t.Fatal(err)
		}
		t.Setenv("HRN_TEST_CONFIG_HRN", "1")
		t.Setenv("HRN_TEST_EXPECT_HOME", root)
		s.HRN.Home = root
		t.Setenv("HRN_TEST_EXPECT_SKILLS", fmt.Sprint(skills))
		app, err := Build(s, os.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]string{"prompt": "review", "dir": root})
		_, err = app.Tools.Run(approval.WithSession(memory.WithUser(t.Context(), "owner"), "test-session"), "delegate_to_hrn", input)
		app.Tools.Close()
		app.Store.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildProviderRefusals(t *testing.T) {
	selected := provider.Config{Name: "chat", Kind: "openai", BaseURL: "http://localhost"}
	for _, tc := range []struct {
		configs []provider.Config
		want    string
	}{
		{[]provider.Config{selected, {Name: "duplicate"}, {Name: "duplicate"}}, "duplicate"},
		{[]provider.Config{{Name: "chat", Kind: "openai", BaseURL: "https://metered.invalid"}}, "allow_metered"},
	} {
		if _, err := Build(Settings{Providers: tc.configs, ChatProvider: "chat"}, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Build = %v, want %q", err, tc.want)
		}
	}
}

func TestBuildMCPStartupTimeout(t *testing.T) {
	s, err := Load(settingsFile(t, `{`+basic+`,"budget":{"timeout":"1ns"}}`))
	if err != nil {
		t.Fatal(err)
	}
	s.MCPServers = []tool.MCPConfig{{
		Name: "stalled", Command: os.Args[0], Args: []string{"-test.run=^TestStalledMCPHelper$"},
		Env: map[string]string{"ADA_TEST_STALLED_MCP": "1"}, Effect: tool.Read,
	}}
	start := time.Now()
	const startupTimeout = 250 * time.Millisecond
	_, err = build(s, nil, startupTimeout)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) < startupTimeout {
		t.Fatalf("Build = %v after %s", err, time.Since(start))
	}
}

func TestBuildFiltersEveryProviderKeyFromHRN(t *testing.T) {
	t.Setenv("HRN_TEST_CONFIG_HRN", "1")
	home := t.TempDir()
	t.Setenv("HRN_TEST_EXPECT_HOME", home)
	t.Setenv("HRN_HOME", t.TempDir())
	t.Setenv("HRN_TEST_CONFIG_SELECTED", "fixture")
	t.Setenv("HRN_TEST_CONFIG_UNUSED", "fixture")
	t.Setenv("ANTHROPIC_API_KEY", "fixture")
	for _, metered := range []bool{false, true} {
		if metered {
			t.Setenv("HRN_TEST_EXPECT_METERED", "1")
		}
		root := t.TempDir()
		l, err := Build(Settings{
			DataDir:      t.TempDir(),
			ChatProvider: "local",
			AllowMetered: metered,
			Providers: []provider.Config{
				{Name: "local", Kind: "openai", BaseURL: "http://localhost", APIKeyEnv: "HRN_TEST_CONFIG_SELECTED"},
				{Name: "unused", APIKeyEnv: "HRN_TEST_CONFIG_UNUSED"},
			},
			Knowledge:      &KnowledgeSettings{TenantID: "t", ProjectID: "p", Backend: "b", Model: "m", Revision: "r"},
			WorkspaceRoots: []string{root},
			HRN:            HRNSettings{Home: home, Path: os.Args[0], Backend: "configured"},
		}, os.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]string{"prompt": "review", "dir": root})
		ctx := approval.WithSession(memory.WithUser(t.Context(), "owner"), "test-session")
		if got, err := l.Tools.Run(ctx, "delegate_to_hrn", input); err != nil || !strings.Contains(got, "filtered") {
			t.Fatalf("allow_metered %v: delegate = %q, %v", metered, got, err)
		}
		if got, err := l.Tools.Run(t.Context(), "search_knowledge", []byte(`{"query":"test"}`)); err != nil || got != "empty" {
			t.Fatal(got, err)
		}
		l.Tools.Close()
		l.Store.Close()
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("HRN_TEST_CONFIG_HRN") == "1" {
		if os.Getenv("HRN_HOME") != os.Getenv("HRN_TEST_EXPECT_HOME") {
			fmt.Fprintln(os.Stderr, "wrong hrn home")
			os.Exit(2)
		}
		if len(os.Args) == 4 && os.Args[1] == "knowledge" && os.Args[2] == "search" {
			fmt.Println(`{"empty_reason":"empty"}`)
			os.Exit(0)
		}
		_, selected := os.LookupEnv("HRN_TEST_CONFIG_SELECTED")
		_, unused := os.LookupEnv("HRN_TEST_CONFIG_UNUSED")
		if selected || unused {
			fmt.Fprintln(os.Stderr, "provider variable reached hrn")
			os.Exit(2)
		}
		if _, key := os.LookupEnv("ANTHROPIC_API_KEY"); key != (os.Getenv("HRN_TEST_EXPECT_METERED") == "1") {
			fmt.Fprintln(os.Stderr, "allow_metered did not decide the API key")
			os.Exit(2)
		}
		fmt.Println(`{"v":1,"seq":1,"type":"hello","protocol":"v1"}`)
		var start struct {
			AttemptID string                     `json:"attempt_id"`
			Task      map[string]json.RawMessage `json:"task"`
		}
		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &start) != nil || start.AttemptID == "" {
			os.Exit(2)
		}
		if want := os.Getenv("HRN_TEST_EXPECT_SKILLS"); want != "" {
			raw, ok := start.Task["skills"]
			if ok != (want == "true") || ok && string(raw) != "true" {
				os.Exit(2)
			}
		}
		fmt.Printf(`{"v":1,"seq":2,"type":"accepted","attempt_id":%q,"run_id":"20261123-120000-abcdef"}`+"\n", start.AttemptID)
		fmt.Printf(`{"v":1,"seq":3,"type":"result","attempt_id":%q,"run_id":"20261123-120000-abcdef","result":{"status":"ok","final":"filtered"}}`+"\n", start.AttemptID)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestStalledMCPHelper(t *testing.T) {
	if os.Getenv("ADA_TEST_STALLED_MCP") != "" {
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func TestLoadDefaultsAndBuild(t *testing.T) {
	settings, err := Load(settingsFile(t, `{`+basic+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if settings.AllowMetered || settings.HRN.Mode != "readonly" || settings.HRN.Timeout != 30*time.Minute || settings.HRN.Path != "hrn" ||
		settings.Budget.MaxIterations != 25 || settings.Budget.MaxTokens != 200000 || settings.Budget.Timeout != time.Hour {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	settings.DataDir = t.TempDir()
	l, err := Build(settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Tools.Close(); l.Store.Close() })
	if l.Provider.Name() != "local" || l.Model != "model" {
		t.Fatalf("loop = %+v", l)
	}
	specs := l.Tools.Specs()
	if len(specs) != 3 || specs[0].Name != (tool.WebFetch{}).Spec().Name || specs[1].Name != "report_missing" || specs[2].Name != "search_memory" {
		t.Fatalf("unexpected tools: %+v", specs)
	}
}

func settingsFile(t *testing.T, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuildPassesIsolationToDelegation(t *testing.T) {
	t.Setenv("HRN_TEST_CONFIG_HRN", "1")
	home := t.TempDir()
	t.Setenv("HRN_TEST_EXPECT_HOME", home)
	root := t.TempDir()
	l, err := Build(Settings{
		DataDir:        t.TempDir(),
		ChatProvider:   "local",
		Providers:      []provider.Config{{Name: "local", Kind: "openai", BaseURL: "http://localhost"}},
		WorkspaceRoots: []string{root},
		HRN:            HRNSettings{Home: home, Path: os.Args[0], Backend: "configured"},
		Isolation:      isolation.Settings{Mode: isolation.Container, Image: "ada-test-image", Gate: filepath.Join(root, "gate")},
	}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Tools.Close(); l.Store.Close() })
	input, _ := json.Marshal(map[string]string{"prompt": "review", "dir": root})
	ctx := approval.WithSession(memory.WithUser(t.Context(), "owner"), "test-session")
	if _, err := l.Tools.Run(ctx, "delegate_to_hrn", input); err == nil || !strings.Contains(err.Error(), "isolation.mode") {
		t.Fatalf("a delegation from outside the desktop ran: %v", err)
	}
	if got, err := l.Tools.Run(isolation.WithLocal(ctx), "delegate_to_hrn", input); err != nil || !strings.Contains(got, "filtered") {
		t.Fatalf("local delegation = %q, %v", got, err)
	}
}
