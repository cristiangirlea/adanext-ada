package channel

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRedactProxyHidesEveryFormOfTheSecret(t *testing.T) {
	h := &Host{manifest: Manifest{SecretEnv: "ADA_X"}, env: []string{"PATH=/bin", `ADA_X=to"ken-123456`}}
	for in, want := range map[string]string{
		`refused "to\"ken-123456.example:443": not listed`:              `refused "[redacted].example:443": not listed`,
		`refused "a.example:443": not listed`:                           `refused "a.example:443": not listed`,
		`ended (exit status 1): refused "xx to\"ken-12...": not listed`: `ended (exit status 1): refused "xx [redacted]...": not listed`,
		`refused "to"ken-123456"`:                                       `refused "[redacted]"`,
	} {
		if got := h.redactProxy(in); got != want {
			t.Errorf("redactProxy(%q) = %q, want %q", in, got, want)
		}
	}
	if got := (&Host{}).redactProxy("plain..."); got != "plain..." {
		t.Errorf("without a secret: %q", got)
	}
}

// The watcher may kill only before the plugin's tree is released: after that its handle or
// process group could be another tree's.
func TestStopWaitsForTheWatcherBeforeRelease(t *testing.T) {
	for range 300 {
		var released, late atomic.Bool
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		done, ended := make(chan struct{}), make(chan struct{})
		c := &process{in: w, out: r, done: done,
			// A kill takes a moment; a release before it ends could free the tree it acts on.
			kill: func() {
				time.Sleep(time.Millisecond)
				late.Store(late.Load() || released.Load())
			},
			release: func() { released.Store(true) },
		}
		c.watch(ended)
		close(done)
		close(ended)
		if err := c.stop(); err != nil {
			t.Fatal(err)
		}
		<-c.watched
		if late.Load() {
			t.Fatal("the watcher killed after the tree was released")
		}
	}
}

func TestRedactProxyLeavesOtherTextAlone(t *testing.T) {
	h := &Host{manifest: Manifest{SecretEnv: "ADA_X"}, env: []string{"ADA_X=zz-secret"}}
	text := `refused "outside.example:443": not listed`
	if got := h.redactProxy(text); !strings.Contains(got, "outside.example") || strings.Contains(got, "[redacted]") {
		t.Fatalf("redactProxy changed unrelated text: %q", got)
	}
}
