//go:build !windows

package main

import "os"

// hideTyping does nothing here: an account's password is kept on Windows only.
func hideTyping(*os.File) (restore func(), ok bool) { return nil, false }
