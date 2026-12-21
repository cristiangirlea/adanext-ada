//go:build !unix && !windows

package isolation

import (
	"fmt"
	"runtime"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

const accountMode = false

// PrepareAccount has no way to start work as another account on this system yet.
func (s Settings) PrepareAccount(execgate.Gate, []string, []string) (*Run, error) {
	return nil, fmt.Errorf("isolation.mode user is not available on %s yet; use none or container", runtime.GOOS)
}
