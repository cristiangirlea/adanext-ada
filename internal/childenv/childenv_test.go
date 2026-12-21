package childenv

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func has(env []string, name string) bool {
	return slices.ContainsFunc(env, func(e string) bool {
		k, _, _ := strings.Cut(e, "=")
		return k == name || runtime.GOOS == "windows" && strings.EqualFold(k, name)
	})
}

func TestBuild(t *testing.T) {
	t.Setenv("ADA_CHILD_LISTED", "yes")
	t.Setenv("ADA_CHILD_TOKEN", "fake credential")
	t.Setenv("ADA_CHILD_EXCLUDED", "yes")
	env, err := Build([]string{"PATH", "ADA_CHILD_LISTED", "ADA_CHILD_EXCLUDED"}, []string{"ADA_CHILD_EXCLUDED"})
	if err != nil {
		t.Fatal(err)
	}
	if !has(env, "ADA_CHILD_LISTED") || !has(env, "PATH") || has(env, "ADA_CHILD_TOKEN") || has(env, "ADA_CHILD_EXCLUDED") {
		t.Fatalf("Build = %q", env)
	}
	if runtime.GOOS == "windows" {
		if env, _ := Build([]string{"ada_child_listed"}, nil); !has(env, "ADA_CHILD_LISTED") {
			t.Fatalf("names compare without case on Windows: %q", env)
		}
		if env, _ := Build([]string{"ADA_CHILD_LISTED"}, []string{"ada_child_listed"}); has(env, "ADA_CHILD_LISTED") {
			t.Fatalf("exclusions compare without case on Windows: %q", env)
		}
		if _, err := Build(System, []string{"systemroot"}); err == nil {
			t.Fatal("SYSTEMROOT was excluded")
		}
	}
}

func TestHRN(t *testing.T) {
	for name, value := range map[string]string{
		"HRN_TEST_CHILD_SETTING": "kept", "HRN_TENANT_TOKEN": "fake", "HRN_SERVER_URL": "fake",
		"HRN_OPERATOR_TOKEN": "fake", "HRN_WORKER_TOKEN": "fake", "HRN_TLS_KEY_FILE": "fake",
		"HRN_DATABASE_URL": "fake", "CLAUDE_CODE_OAUTH_TOKEN": "fake", "ANTHROPIC_API_KEY": "fake",
		"ANTHROPIC_AUTH_TOKEN": "fake", "ADA_CHILD_CHANNEL_TOKEN": "fake", "LC_CTYPE": "C", "CODEX_HOME": "x",
		"GCM_CREDENTIAL_STORE": "x", "GCM_PAT_TOKEN": "fake", "GCM_GITHUB_AUTHMODES": "x", "GCM_AZREPOS_PAT": "fake", "GOOGLE_CLOUD_PROJECT": "x", "AGY_ACCOUNT": "x",
		"ANTHROPIC_BASE_URL": "fake", "AWS_PROFILE": "x", "GEMINI_API_KEY": "fake", "ANTHROPIC_MODEL": "x",
	} {
		t.Setenv(name, value)
	}
	env, err := HRN([]string{"HRN_OPERATOR_TOKEN"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"PATH", "HRN_TEST_CHILD_SETTING", "HRN_TENANT_TOKEN", "HRN_SERVER_URL", "CLAUDE_CODE_OAUTH_TOKEN", "LC_CTYPE", "CODEX_HOME", "GCM_CREDENTIAL_STORE", "GCM_GITHUB_AUTHMODES", "GOOGLE_CLOUD_PROJECT", "AGY_ACCOUNT", "ANTHROPIC_MODEL"} {
		if !has(env, name) {
			t.Errorf("hrn did not get %s", name)
		}
	}
	for _, name := range []string{"HRN_OPERATOR_TOKEN", "HRN_WORKER_TOKEN", "HRN_TLS_KEY_FILE", "HRN_DATABASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ADA_CHILD_CHANNEL_TOKEN", "GCM_PAT_TOKEN", "GCM_AZREPOS_PAT", "ANTHROPIC_BASE_URL", "AWS_PROFILE", "GEMINI_API_KEY"} {
		if has(env, name) {
			t.Errorf("hrn got %s", name)
		}
	}
	env, _ = HRN(nil, true)
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "AWS_PROFILE", "GEMINI_API_KEY"} {
		if !has(env, name) {
			t.Errorf("with metered keys, hrn did not get %s", name)
		}
	}
	if has(env, "HRN_OPERATOR_TOKEN") || has(env, "GCM_PAT_TOKEN") {
		t.Errorf("with metered keys: %q", env)
	}
	if runtime.GOOS != "windows" {
		// hrn compares names without case, so Ada does too.
		t.Setenv("http_proxy", "x")
		t.Setenv("hrn_test_lower", "x")
		t.Setenv("HRN_my_token", "fake")
		t.Setenv("Gcm_Pat_Token", "fake")
		env, _ = HRN(nil, false)
		if !has(env, "http_proxy") || !has(env, "hrn_test_lower") || has(env, "HRN_my_token") || has(env, "Gcm_Pat_Token") {
			t.Errorf("names without case: %q", env)
		}
	}
}

func TestAlwaysPassed(t *testing.T) {
	for _, name := range []string{"PATH", "lang", "LC_ALL", "SystemRoot", "XDG_CONFIG_HOME", "xdg_state_home"} {
		if !AlwaysPassed(name) {
			t.Errorf("%s is not always passed", name)
		}
	}
	for _, name := range slices.Concat(System, Gate) {
		if !AlwaysPassed(name) {
			t.Errorf("%s is not always passed", name)
		}
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ADA_KEY", "DOCKER_HOST", "XDG_DATA_HOME", "HRN_KEY"} {
		if AlwaysPassed(name) {
			t.Errorf("%s is always passed", name)
		}
	}
}

func TestReserved(t *testing.T) {
	for _, name := range []string{"PATH", "path", "HOME", "SystemRoot", "XDG_CONFIG_HOME", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "HRN_ANYTHING", "LC_CTYPE", "HTTPS_PROXY", "GCM_CREDENTIAL_STORE", "AWS_PROFILE", "GOOGLE_CLOUD_PROJECT", "DOCKER_HOST", "docker_config", "CONTAINER_HOST", "CONTAINERS_CONF"} {
		if !Reserved(name) {
			t.Errorf("%s is not reserved", name)
		}
	}
	for _, name := range Runtime {
		if !Reserved(name) {
			t.Errorf("%s is not reserved", name)
		}
	}
	for _, name := range []string{"ADA_TELEGRAM_TOKEN", "DISCORD_BOT_TOKEN", "HRNX_TOKEN"} {
		if Reserved(name) {
			t.Errorf("%s is reserved", name)
		}
	}
}
