//go:build !windows

package isolation

import (
	"fmt"
	"os"
	"runtime"
)

// errNoPassword says why these do nothing here: sudo starts the account's work on Linux and macOS.
func errNoPassword() error {
	return fmt.Errorf("an account's password is kept on Windows only; %s starts the account's work through sudo", runtime.GOOS)
}

// StorePassword keeps an account's password on Windows only.
func StorePassword(account, password string) error { return errNoPassword() }

// ForgetPassword removes an account's password on Windows only.
func ForgetPassword(account string) error { return errNoPassword() }

// RunAs is the launcher on Windows only.
func RunAs(args []string) int {
	fmt.Fprintf(os.Stderr, "ada %s: only on Windows\n", RunAsCommand)
	return 126
}
