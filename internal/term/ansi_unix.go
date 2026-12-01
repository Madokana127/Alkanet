//go:build !windows

package term

import "os"

func supportsANSI(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
