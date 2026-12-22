//go:build unix

package sources

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// killChildren makes a timeout of cmd kill the processes it started too:
// cmd gets its own process group, and the whole group is killed.
func killChildren(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
