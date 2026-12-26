//go:build !darwin && !dragonfly && !freebsd && !netbsd && !openbsd && !linux && !windows

package chat

import "os"

func isTerminalFile(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
