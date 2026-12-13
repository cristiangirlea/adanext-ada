//go:build unix

package memory

import "syscall"

// A pipe swapped in after Lstat must not stall the read.
const briefOpenFlag = syscall.O_NONBLOCK
