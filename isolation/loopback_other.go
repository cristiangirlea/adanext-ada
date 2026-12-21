//go:build !linux

package isolation

import (
	"os/exec"

	"github.com/cristiangirlea/adanext-ada/internal/proctree"
)

// startTree starts the gate's proxy in a process tree of its own: on Windows a job that ends with
// Ada, without a window; elsewhere a process group, which ends at its first write once Ada is gone.
func startTree(cmd *exec.Cmd) (kill, release func(), err error) {
	return proctree.Start(cmd)
}
