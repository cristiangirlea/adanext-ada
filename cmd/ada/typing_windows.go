package main

import (
	"os"
	"syscall"
)

var setConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

// hideTyping stops a console showing what is typed; ok is false when f is not a console.
func hideTyping(f *os.File) (restore func(), ok bool) {
	h := syscall.Handle(f.Fd())
	var mode uint32
	if syscall.GetConsoleMode(h, &mode) != nil {
		return nil, false
	}
	const echoInput = 0x4
	if r, _, _ := setConsoleMode.Call(uintptr(h), uintptr(mode&^echoInput)); r == 0 {
		return nil, false
	}
	return func() { setConsoleMode.Call(uintptr(h), uintptr(mode)) }, true
}
