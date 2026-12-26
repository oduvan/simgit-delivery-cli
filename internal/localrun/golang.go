package localrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// library is the import path of the client library for Go.
const library = "github.com/oduvan/simgit-delivery-go"

// OldestGo is the oldest version of Go that the library knows.
const OldestGo = "1.24"

// InGo says whether the program is written in Go.
func (p Program) InGo() bool { return filepath.Ext(p.File) == ".go" }

// NotBuilt is the error of a program in Go that does not build.
type NotBuilt struct{ File, Said string }

func (e NotBuilt) Error() string {
	return fmt.Sprintf("%s does not build:\n%s", e.File, strings.TrimSpace(e.Said))
}

// made is what was made of a program in Go.
type made struct {
	mod     string // the go.mod it is built with
	program string // the finished program. The one that the player starts has none
}

// build builds the programs in Go. The library is the one that the runner brings, so it fits the city.
// What is built lies in a folder of its own until tidy is called.
func (r *run) build(ctx context.Context) (tidy func(), err error) {
	tidy = func() {}
	if !slices.ContainsFunc(r.Programs, Program.InGo) {
		return tidy, nil
	}
	if r.ready.Go == nil {
		return tidy, errors.New("this runner brings no library for programs in Go. A newer one may")
	}
	forget(os.TempDir(), time.Now().Add(-forgotten))
	folder, err := os.MkdirTemp("", front)
	if err != nil {
		return tidy, err
	}
	tidy = func() { _ = os.RemoveAll(folder) }
	if err := os.WriteFile(filepath.Join(folder, mark), nil, 0o600); err != nil {
		return tidy, err
	}
	r.temporary = folder
	r.made = make([]made, len(r.Programs))
	for i, p := range r.Programs {
		if !p.InGo() {
			continue
		}
		one := made{mod: filepath.Join(folder, strconv.Itoa(i+1)+".mod")}
		if err := r.module(ctx, p, one.mod); err != nil {
			return tidy, err
		}
		if i > 0 || !r.Debug {
			one.program = filepath.Join(folder, strconv.Itoa(i+1), "main")
			if runtime.GOOS == "windows" {
				one.program += ".exe"
			}
			_, _ = fmt.Fprintf(r.Err, "Building %s\n", show.Clean(p.Name)) // the first time it can take a while
			if err := r.compile(ctx, p, one); err != nil {
				return tidy, err
			}
		}
		r.made[i] = one
	}
	return tidy, nil
}

// module writes the go.mod that a program is built with: that of the player, with the library of the runner. The
// player's own is not touched.
func (r *run) module(ctx context.Context, p Program, to string) error {
	found, err := r.tool(ctx, p, "env", "GOMOD", "GOHOSTOS", "GOHOSTARCH")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimSuffix(found, "\n"), "\r", ""), "\n")
	if len(lines) != 3 {
		return fmt.Errorf("go env says what cannot be read: %q", found)
	}
	from := lines[0]
	r.machine = [2]string(lines[1:])
	if from == os.DevNull {
		return NotBuilt{p.File, `There is no go.mod in its folder. Run "go mod init" there first.`}
	}
	for _, end := range []string{".mod", ".sum"} {
		text, err := os.ReadFile(strings.TrimSuffix(from, ".mod") + end)
		if errors.Is(err, os.ErrNotExist) && end == ".sum" {
			break
		}
		if err == nil {
			err = os.WriteFile(strings.TrimSuffix(to, ".mod")+end, text, 0o600)
		}
		if err != nil {
			return err
		}
	}
	said, err := r.tool(ctx, p, "mod", "edit", "-json", from)
	if err != nil {
		return err
	}
	var mod struct{ Go string }
	if err := json.Unmarshal([]byte(said), &mod); err != nil {
		return fmt.Errorf("go mod edit says what cannot be read: %w", err)
	}
	edit := []string{"mod", "edit", "-droprequire=" + library, "-dropreplace=" + library}
	if version.Compare("go"+mod.Go, "go"+OldestGo) < 0 {
		edit = append(edit, "-go="+OldestGo) // a module cannot be older than the library it uses
	}
	if _, err := r.tool(ctx, p, append(edit, to)...); err != nil {
		return named(err, to)
	}
	// "go mod edit" takes no path with an @ in it, and a go.mod does.
	f, err := os.OpenFile(to, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "\nrequire %s v0.0.0\n\nreplace %[1]s => %[2]q\n", library, *r.ready.Go)
	return errors.Join(err, f.Close())
}

// compile makes the finished program.
func (r *run) compile(ctx context.Context, p Program, to made) error {
	// Go also builds a package that is no program, and says nothing about it. What else is wrong it says itself.
	if name, err := r.tool(ctx, p, "list", "-modfile="+to.mod, "-mod=readonly", "-f", "{{.Name}}", "."); err == nil && strings.TrimSpace(name) != "main" {
		return NotBuilt{p.File, fmt.Sprintf("It belongs to the package %s. A program has to be in the package main.", strings.TrimSpace(name))}
	}
	_, err := r.tool(ctx, p, "build", "-modfile="+to.mod, "-mod=readonly", "-buildvcs=false", "-o", to.program, ".")
	return named(err, to.mod)
}

// tool runs Go in the folder of a program, and returns what it answers. When Go says no, that is an error of the
// program.
func (r *run) tool(ctx context.Context, p Program, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, r.Go, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) } // so that it ends what it started
	cmd.WaitDelay = leaving
	cmd.Dir = filepath.Dir(p.File)
	// A go.work of the player's and another go.mod do not go together. What Go leaves behind when it is broken off
	// goes with the folder of this run. The program runs on this machine, for whichever one the player builds
	// otherwise.
	cmd.Env = append(Without(r.Env, "DELIVERY_KEY"), "GOWORK=off", "GO111MODULE=on", "GOTMPDIR="+r.temporary)
	if r.machine[0] != "" {
		cmd.Env = append(cmd.Env, "GOOS="+r.machine[0], "GOARCH="+r.machine[1])
	}
	said := &said{downloads: r.Err}
	cmd.Stderr = said
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if ended := (*exec.ExitError)(nil); errors.As(err, &ended) {
		return "", NotBuilt{p.File, said.rest.String()}
	}
	return string(out), err
}

// said keeps what Go says. What it downloads, such as a newer Go, is shown at once: it can take minutes.
type said struct {
	rest      bytes.Buffer
	downloads io.Writer
}

func (s *said) Write(p []byte) (int, error) {
	for line := range bytes.Lines(p) {
		if bytes.HasPrefix(line, []byte("go: downloading ")) {
			_, _ = io.WriteString(s.downloads, show.Lines(string(line)))
		} else {
			s.rest.Write(line)
		}
	}
	return len(p), nil
}

// named calls the go.mod that this package wrote by the name of the player's. Go writes the path to it in
// several ways.
func named(err error, mod string) error {
	if wrong := (NotBuilt{}); errors.As(err, &wrong) {
		folder, file := filepath.Split(mod)
		path := regexp.MustCompile(`[^\s"]*` + regexp.QuoteMeta(filepath.Base(folder)) + `[/\\]+` + regexp.QuoteMeta(file))
		wrong.Said = path.ReplaceAllLiteralString(wrong.Said, "go.mod")
		return wrong
	}
	return err
}

// front is how the name of a folder with built programs begins.
const front = "delivery-go-"

// mark is an empty file in each of these folders. A folder of somebody else can have a name that begins so too,
// and it is not touched.
const mark = ".made-by-delivery-run"

// forgotten is how old such a folder must be before another run removes it.
const forgotten = 24 * time.Hour

// forget removes the folders of runs that were killed before they could do it. What cannot be removed belongs
// to somebody else.
func forget(dir string, before time.Time) {
	all, _ := os.ReadDir(dir)
	for _, one := range all {
		if !one.IsDir() || !strings.HasPrefix(one.Name(), front) {
			continue
		}
		folder := filepath.Join(dir, one.Name())
		if _, err := os.Stat(filepath.Join(folder, mark)); err != nil {
			continue
		}
		if info, err := one.Info(); err == nil && info.ModTime().Before(before) {
			_ = os.RemoveAll(folder)
		}
	}
}
