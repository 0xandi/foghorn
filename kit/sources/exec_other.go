//go:build !unix

package sources

import "os/exec"

// killChildren does nothing here: a timeout kills only the command itself.
func killChildren(*exec.Cmd) {}
