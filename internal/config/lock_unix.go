//go:build !windows

package config

import (
	"os"
	"syscall"
)

func lockConfig(file *os.File) error {
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			return err
		}
	}
}
