package localrun

import (
	"os/exec"
	"syscall"
)

// apart puts a program where Ctrl-C in the terminal does not reach it.
func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
