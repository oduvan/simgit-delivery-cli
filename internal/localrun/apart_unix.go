//go:build !windows

package localrun

import (
	"os/exec"
	"syscall"
)

// apart puts a program where Ctrl-C in the terminal does not reach it.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
