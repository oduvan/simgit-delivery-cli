package localrun

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// DebugFile is where a run with Debug writes the values that the first program needs, in the folder of that program. An editor can read
// such a file, so that its debugger starts the program without anybody copying a value.
const DebugFile = ".delivery/debug.env"

// explain says how the player starts the first program, in an editor or a debugger of any kind. It returns what takes the file with
// the values away again.
func (r *run) explain(p Program, env []string) (tidy func()) {
	var to io.Writer = r.out
	if r.JSON {
		to = r.Err
	}
	folder, err := filepath.Abs(filepath.Dir(p.File))
	if err != nil {
		folder = filepath.Dir(p.File)
	}
	values := func(names ...string) (lines []string) {
		for _, name := range names {
			lines = append(lines, name+"="+value(env, name))
		}
		return lines
	}
	how, needs := "", []string{}
	if p.InGo() {
		// The debugger builds the program itself, again after every change.
		mod := "-modfile=" + r.made[0].mod
		if strings.Contains(mod, " ") {
			mod = "'" + mod + "'"
		}
		how = fmt.Sprintf("  the folder        %s\n  the build flags   %s -mod=readonly\n", folder, mod)
		needs = append([]string{"GOWORK=off"}, values("DELIVERY_SOCKET")...)
		// Some editors take away a quote at the beginning or the end of a value. So a flag without one stands on both sides.
		tidy, err = r.leave(folder, append(needs, "GOFLAGS=-mod=readonly "+mod+" -mod=readonly"))
	} else {
		how = fmt.Sprintf("  the folder    %s\n  the module    %s -m delivery %s\n", folder, r.Python, filepath.Base(p.File))
		needs = values("DELIVERY_SOCKET", "PYTHONPATH", "PYTHONHASHSEED", "PYTHONSAFEPATH")
		tidy, err = r.leave(folder, needs)
	}
	also := "The values are in " + DebugFile + " there too, for an editor that can read them.\n"
	if err != nil {
		also = "The file " + DebugFile + " for your editor could not be written: " + show.Clean(err.Error()) + "\n"
	}
	_, _ = fmt.Fprintf(to, "The city waits for %s. Start it in your editor or your debugger:\n%s  %s\n%s", p.Name, how, strings.Join(needs, "\n  "), also)
	return tidy
}

// leave writes the file for the editor. Its folder tells git to look away, when the player has not told git something else there. Another run in the same folder takes the file over, and
// then it stays when this one ends.
func (r *run) leave(folder string, values []string) (tidy func(), err error) {
	file := filepath.Join(folder, filepath.FromSlash(DebugFile))
	own, ignore := filepath.Dir(file), filepath.Join(filepath.Dir(file), ".gitignore")
	text, all := []byte(strings.Join(values, "\n")+"\n"), []byte("*\n")
	tidy = func() {
		if is, err := os.ReadFile(file); err == nil && bytes.Equal(is, text) {
			_ = os.Remove(file)
			if is, err := os.ReadFile(ignore); err == nil && bytes.Equal(is, all) {
				_ = os.Remove(ignore)
			}
			_ = os.Remove(own) // only when nothing else is in it
		}
	}
	if err = os.MkdirAll(own, 0o700); err != nil {
		return tidy, err
	}
	if _, there := os.Lstat(ignore); there != nil {
		if err = os.WriteFile(ignore, all, 0o600); err != nil {
			return tidy, err
		}
	}
	return tidy, os.WriteFile(file, text, 0o600)
}
