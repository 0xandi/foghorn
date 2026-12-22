//go:build unix

package config

import (
	"os"
	"syscall"
)

// foreignOwner reports whether info belongs to a user other than the one
// running the app and other than root.
func foreignOwner(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid != uint32(os.Geteuid()) && st.Uid != 0
}
