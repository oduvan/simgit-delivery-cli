//go:build !windows

package localrun

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// TestCtrlCDoesNotReachTheRunner: it is ended after the programs, so it must not be in the group
// of the terminal.
func TestCtrlCDoesNotReachTheRunner(t *testing.T) {
	r := try(t, "plays", "wait")
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		defer stop()
		for range 500 {
			text, _ := os.ReadFile(filepath.Join(r.home, "runner-is-alive"))
			if pid, err := strconv.Atoi(string(text)); err == nil {
				if group, err := syscall.Getpgid(pid); err != nil || group != pid {
					t.Errorf("the runner %d is in the group %d, %v", pid, group, err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("the runner never began")
	}()
	_, _ = r.run(ctx)
}
