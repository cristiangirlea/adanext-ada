package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/cristiangirlea/adanext-ada/isolation"
)

// Replaced in tests, which never touch the user's credential store.
var (
	storePassword  = isolation.StorePassword
	forgetPassword = isolation.ForgetPassword
)

// isolationCommand keeps or forgets the password Ada starts the low-privilege account's work with.
// The password is read from standard input, never from an argument, and is never printed.
func isolationCommand(args []string, in io.Reader, diagnostics io.Writer) error {
	const usage = "usage: ada isolation password ACCOUNT | forget ACCOUNT"
	if len(args) != 2 {
		return errors.New(usage)
	}
	switch args[0] {
	case "forget":
		return forgetPassword(args[1])
	case "password":
		password, err := readSecret(in, diagnostics, fmt.Sprintf("Password of the account %s: ", terminalField(args[1])))
		if err != nil {
			return err
		}
		return storePassword(args[1], password)
	}
	return errors.New(usage)
}

// readSecret reads one line; at a terminal it asks first and the typing is not shown.
func readSecret(in io.Reader, diagnostics io.Writer, prompt string) (string, error) {
	if f, ok := in.(*os.File); ok {
		if restore, ok := hideTyping(f); ok {
			fmt.Fprint(diagnostics, prompt)
			defer func() {
				restore()
				fmt.Fprintln(diagnostics)
			}()
		}
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && (err != io.EOF || line == "") {
		return "", fmt.Errorf("read the password: no line on standard input")
	}
	return strings.TrimRight(line, "\r\n"), nil
}
