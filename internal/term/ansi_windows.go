//go:build windows

package term

import (
	"os"
	"syscall"
)

var setConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

func supportsANSI(file *os.File) bool {
	const virtualTerminalOutput = 0x0001 | 0x0004 // Process output and interpret ANSI sequences.
	var mode uint32
	if err := syscall.GetConsoleMode(syscall.Handle(file.Fd()), &mode); err != nil {
		return false
	}
	if mode&virtualTerminalOutput == virtualTerminalOutput {
		return true
	}
	ok, _, _ := setConsoleMode.Call(file.Fd(), uintptr(mode|virtualTerminalOutput))
	return ok != 0
}
