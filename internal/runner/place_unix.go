//go:build !windows

package runner

import "os"

// place gives a file its name. A file that has it already is replaced in one step, and who runs it keeps it.
func place(from, to string) error { return os.Rename(from, to) }
