package learn

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestGitGetsOnlyTheAllowlist(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	// Git reads configuration from these variables, so one that reached it would show here.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "ada.leak")
	t.Setenv("GIT_CONFIG_VALUE_0", "inherited")
	out, err := git(context.Background(), dir, "config", "--get", "ada.leak")
	if strings.Contains(string(out), "inherited") {
		t.Fatalf("git inherited a GIT_ variable: %q", out)
	}
	if err == nil {
		t.Fatal("git found a key that was only in the environment")
	}
	if out, err = git(context.Background(), dir, "rev-parse", "--git-dir"); err != nil || strings.TrimSpace(string(out)) == "" {
		t.Fatalf("git does not run with the allowlist: %q, %v", out, err)
	}
}
