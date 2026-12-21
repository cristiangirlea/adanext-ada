// Package childenv builds the environment of every process Ada starts from an allowlist, so a
// key or token reaches a child only when that child is named as needing it.
package childenv

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
)

// System are what a program needs to start and find its files, on every system.
var System = []string{
	"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "windir", "ComSpec",
	"TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "LANG", "LC_ALL",
}

// hrnNames are what hrn passes on to the agents it runs: the user, the terminal, proxies, where
// each agent and toolchain keeps its files.
var hrnNames = []string{
	"USER", "USERNAME", "LOGNAME", "SHELL", "TERM", "COLORTERM", "TZ",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CLI_HOME", "OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR",
	"GOPATH", "GOROOT", "GOCACHE", "GOMODCACHE", "GOTOOLCHAIN", "GOPROXY", "GOPRIVATE", "GONOSUMDB", "GOFLAGS",
	"JAVA_HOME", "CARGO_HOME", "RUSTUP_HOME", "NVM_DIR", "PNPM_HOME", "BUN_INSTALL", "VIRTUAL_ENV", "PYENV_ROOT",
	"ANDROID_HOME", "ANDROID_SDK_ROOT",
	"HOMEDRIVE", "HOMEPATH", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432", "PROGRAMDATA", "ALLUSERSPROFILE",
	"COMMONPROGRAMFILES", "COMMONPROGRAMFILES(X86)", "COMMONPROGRAMW6432", "PUBLIC", "OS", "COMPUTERNAME",
	"USERDOMAIN", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "PSMODULEPATH", "CLAUDE_CODE_GIT_BASH_PATH",
	"GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_QUOTA_PROJECT", "GOOGLE_CLOUD_LOCATION", "GOOGLE_CLOUD_REGION",
	"GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GENAI_USE_GCA", "GOOGLE_GENAI_USE_ENTERPRISE", "GOOGLE_APPLICATION_CREDENTIALS",
	"AGY_ACCOUNT", "AGY_ADC_AUTH", "ANTIGRAVITY_GEMINI_DIR", "ANTIGRAVITY_APP_DATA_DIR",
	"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
}

// Runtime are what docker and podman read besides System; an isolated job's runtime gets them.
var Runtime = []string{
	"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY",
	"CONTAINER_HOST", "CONTAINERS_CONF", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
}

// Gate are passed to adanext-exec even when a command's environment leaves them out, so it finds
// the user's policy and audit directory.
var Gate = []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME"}

// hrnLogins are the credentials hrn itself needs: the claude plan login and the knowledge service.
var hrnLogins = []string{"CLAUDE_CODE_OAUTH_TOKEN", "HRN_TENANT_TOKEN", "HRN_SERVER_URL"}

// meteredKeys reach hrn only with allow_metered: the API keys, and where claude sends a key
// billed per token (a gateway or a cloud provider).
var meteredKeys = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "GEMINI_API_KEY", "GOOGLE_API_KEY",
	"ANTHROPIC_BASE_URL", "ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL",
	"ANTHROPIC_VERTEX_PROJECT_ID", "ANTHROPIC_FOUNDRY_RESOURCE", "CLOUD_ML_REGION",
	"AWS_REGION", "AWS_DEFAULT_REGION", "AWS_PROFILE", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
}

func named(list []string, name string) bool {
	return slices.ContainsFunc(list, func(n string) bool {
		return n == name || runtime.GOOS == "windows" && strings.EqualFold(n, name)
	})
}

func secretLooking(upper string) bool {
	for _, word := range []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH"} {
		if strings.Contains(upper, word) {
			return true
		}
	}
	return false
}

// hrnSetting passes hrn's own settings, never a credential or an address that can hold one.
func hrnSetting(upper string) bool {
	return strings.HasPrefix(upper, "HRN_") && !secretLooking(upper) && !strings.Contains(upper, "_URL")
}

// gcmSetting passes Git Credential Manager's settings by hrn's rule: CREDENTIAL and AUTH are
// plain words in their names (GCM_CREDENTIAL_STORE, GCM_GITHUB_AUTHMODES).
func gcmSetting(upper string) bool {
	rest, ok := strings.CutPrefix(upper, "GCM_")
	if !ok {
		return false
	}
	rest = "_" + strings.ReplaceAll(rest, "CREDENTIAL", "")
	for _, suffix := range []string{"_TOKEN", "_KEY", "_PAT", "_AUTH"} {
		if strings.HasSuffix(rest, suffix) {
			return false
		}
	}
	for _, part := range []string{"SECRET", "PASSWORD", "PASSWD", "PRIVATE_KEY", "_TOKEN_"} {
		if strings.Contains(rest, part) {
			return false
		}
	}
	return true
}

func build(without []string, keep func(name string) bool) ([]string, error) {
	if runtime.GOOS == "windows" && named(without, "SYSTEMROOT") {
		return nil, fmt.Errorf("cannot exclude SYSTEMROOT, which every Windows program needs")
	}
	env := []string{}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name != "" && keep(name) && !named(without, name) {
			env = append(env, entry)
		}
	}
	return env, nil
}

// Build returns the set variables among names, without those in without.
func Build(names, without []string) ([]string, error) {
	return build(without, func(name string) bool { return named(names, name) })
}

// HRN returns hrn's environment: System, what hrn passes to its agents, its own settings and
// logins, and the metered keys only when apiKeys is set. Names compare without case on every
// system, as hrn compares them, so http_proxy passes and HRN_my_token does not.
func HRN(without []string, apiKeys bool) ([]string, error) {
	allowed := slices.Concat(System, hrnNames, hrnLogins)
	if apiKeys {
		allowed = slices.Concat(allowed, meteredKeys)
	}
	return build(without, func(name string) bool {
		key := strings.ToUpper(name)
		return slices.ContainsFunc(allowed, func(n string) bool { return strings.EqualFold(n, key) }) ||
			hrnSetting(key) || gcmSetting(key) || strings.HasPrefix(key, "LC_")
	})
}

// AlwaysPassed reports whether some program Ada starts gets name even when told to leave it out,
// so a key kept under it would reach that program. Names compare without case on every system.
func AlwaysPassed(name string) bool {
	return slices.ContainsFunc(slices.Concat(System, Gate), func(n string) bool { return strings.EqualFold(n, name) })
}

// Reserved reports whether name is passed to a program other than a channel plugin, so a plugin's
// secret under that name would reach it too.
func Reserved(name string) bool {
	upper := strings.ToUpper(name)
	for _, list := range [][]string{System, hrnNames, hrnLogins, meteredKeys, Runtime} {
		if slices.ContainsFunc(list, func(n string) bool { return strings.EqualFold(n, upper) }) {
			return true
		}
	}
	return strings.HasPrefix(upper, "HRN_") || strings.HasPrefix(upper, "LC_") || strings.HasPrefix(upper, "GCM_")
}
