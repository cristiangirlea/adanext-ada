package isolation

import (
	"os/exec"
	"syscall"

	"github.com/cristiangirlea/adanext-ada/internal/proctree"
)

// startTree starts the gate's proxy in a process group of its own, asked to stop when Ada ends.
func startTree(cmd *exec.Cmd) (kill, release func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return proctree.Manage(cmd)
}
