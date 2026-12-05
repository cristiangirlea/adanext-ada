//go:build unix

package isolation

import "syscall"

const openNonblock = syscall.O_NONBLOCK
