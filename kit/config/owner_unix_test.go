//go:build unix

package config

import (
	"os"
	"syscall"
	"testing"
)

// A file of another user, root aside, may hold commands that user chose.
func TestForeignOwner(t *testing.T) {
	path := write(t, "watch: []\n")
	me := uint32(os.Geteuid())
	for _, tt := range []struct {
		uid  uint32
		want bool
	}{{me, false}, {0, false}, {me + 1, me+1 != 0}} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		info.Sys().(*syscall.Stat_t).Uid = tt.uid
		if got := foreignOwner(info); got != tt.want {
			t.Errorf("uid %d: foreignOwner = %v, want %v", tt.uid, got, tt.want)
		}
	}
}
