package runner

import "syscall"

// place gives a file its name, when no other file has this name. A good file is never replaced here: while
// Windows does that, a run that starts it at the same moment does not find it.
func place(from, to string) error {
	a, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return syscall.MoveFile(a, b)
}
