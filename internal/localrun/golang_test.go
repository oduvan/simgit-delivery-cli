package localrun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/localrun/fakes"
)

const waits = `package main

import delivery "github.com/oduvan/simgit-delivery-go"

func main() { delivery.Run() }
`

const plainMod = "module cars\n\ngo 1.24\n"

// tryGo prepares a run of a program in Go. The files are named by their paths below the folder of the run.
func tryGo(t *testing.T, runner, start string, files map[string]string) *tried {
	t.Helper()
	r := try(t, runner)
	var err error
	if r.Go, err = exec.LookPath("go"); err != nil {
		t.Fatal(err)
	}
	library := t.TempDir()
	if err := fakes.Library(library); err != nil {
		t.Fatal(err)
	}
	r.Env = append(r.Env, "FAKE_LIBRARY="+library)
	temporary := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} { // Windows asks for the last two
		t.Setenv(name, temporary)
		r.Env = append(r.Env, name+"="+temporary)
	}
	t.Cleanup(func() {
		if left, _ := os.ReadDir(os.TempDir()); len(left) != 0 {
			t.Errorf("the run left %v behind", left)
		}
	})
	r.has(files)
	r.Programs = []Program{{File: filepath.Join(r.home, filepath.FromSlash(start)), Name: "main.go", Company: "Red Line"}}
	return r
}

func (r *tried) has(files map[string]string) {
	r.t.Helper()
	for name, text := range files {
		file := filepath.Join(r.home, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(text), 0o600)); err != nil {
			r.t.Fatal(err)
		}
	}
}

// TestProgramsInGo plays one that has a folder of its own code, one of the same module, and one in Python.
func TestProgramsInGo(t *testing.T) {
	// The module names the library as it is on GitHub, another place for it, and an older Go.
	mod := `module example.com/ana-k/cars

go 1.21

toolchain go1.21.3

require github.com/oduvan/simgit-delivery-go v0.4.0

replace github.com/oduvan/simgit-delivery-go => ../nowhere
`
	r := tryGo(t, "plays", "cars/main.go", map[string]string{
		"cars/.git/HEAD": "", // a repository that git does not want to look at, such as one of another user
		"cars/go.mod":    mod, "cars/go.sum": "", "cars/plan/plan.go": "package plan\n\nconst Name = \"the plan\"\n",
		"cars/main.go": `package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"

	"example.com/ana-k/cars/plan"
	delivery "github.com/oduvan/simgit-delivery-go"
)

func main() {
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	here, _ := os.Getwd()
	fmt.Println(plan.Name, "of", filepath.Base(here), "with", more, "typed", line)
	fmt.Printf("key %q, mine %q, path %q.\n", os.Getenv("DELIVERY_KEY"), os.Getenv("MINE"), os.Getenv("PYTHONPATH"))
	delivery.Run()
}
`,
		"cars/more.go":       "package main\n\nconst more = \"another file\"\n",
		"cars/rival/main.go": strings.Replace(waits, "{ ", "{ println(\"here is the rival\"); ", 1),
		"old/main.py":        "say hello",
	})
	r.Programs = append(r.Programs, Program{File: filepath.Join(r.home, "cars/rival/main.go"), Name: "rival", Company: "Rival"},
		Program{File: filepath.Join(r.home, "old/main.py"), Name: "main.py", Company: "Old"})
	r.In, r.Start.Until = strings.NewReader("a word\n"), ptr(int64(5))
	r.Env = append(r.Env, "MINE=kept", "PYTHONPATH=/my/own", "GOFLAGS=-mod=vendor", "GO111MODULE=off", "GOWORK="+filepath.Join(r.home, "go.work"))
	s, err := r.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Ended != Finished || len(s.Programs) != 3 {
		t.Errorf("the summary is %+v", s)
	}
	r.shows("the plan of cars with another file typed a word", `key "", mine "kept", path "/my/own".`, "main.py  hello")
	if !strings.Contains(r.err.String(), "rival    here is the rival") {
		t.Errorf("the second program prints %q", r.err)
	}
	if now, _ := os.ReadFile(filepath.Join(r.home, "cars/go.mod")); string(now) != mod {
		t.Errorf("the go.mod of the player is now\n%s", now)
	}
}

func TestAProgramInGoThatDoesNotBuild(t *testing.T) {
	for what, c := range map[string]struct {
		files map[string]string
		says  []string
	}{
		"two mistakes": {map[string]string{"go.mod": plainMod, "main.go": "package main\n\nfunc main() {\n\tone()\n\ttwo()\n}\n"},
			[]string{filepath.FromSlash("/main.go does not build:\n"), filepath.FromSlash("./main.go:4:2: undefined: one"), filepath.FromSlash("./main.go:5:2: undefined: two")}},
		"no go.mod":       {map[string]string{"main.go": waits}, []string{`There is no go.mod in its folder. Run "go mod init" there first.`}},
		"a broken go.mod": {map[string]string{"go.mod": "module cars\n\ngo 1.24\n\nrequire\n", "main.go": waits}, []string{"go.mod:5:"}},
		"no program":      {map[string]string{"go.mod": plainMod, "main.go": "package cars\n"}, []string{"It belongs to the package cars. A program has to be in the package main."}},
		"no main":         {map[string]string{"go.mod": plainMod, "main.go": "package main\n"}, []string{"function main is undeclared"}},
		"a newer Go":      {map[string]string{"go.mod": "module cars\n\ngo 1.99\n", "main.go": waits}, []string{"go.mod requires go >= 1.99"}},
		"no such module":  {map[string]string{"go.mod": plainMod, "main.go": strings.Replace(waits, "import", "import _ \"example.com/town\"\nimport", 1)}, []string{"main.go:3:8:", "example.com/town"}},
	} {
		t.Run(what, func(t *testing.T) {
			r := tryGo(t, "plays", "main.go", c.files)
			r.Env = append(r.Env, "GOTOOLCHAIN=local")
			_, err := r.run(context.Background())
			if wrong := (NotBuilt{}); !errors.As(err, &wrong) {
				t.Fatalf("the run ends with %v\n%s", err, r.out)
			}
			for _, text := range c.says {
				if !strings.Contains(err.Error(), text) {
					t.Errorf("it does not say %q:\n%s", text, err)
				}
			}
			if strings.Contains(err.Error(), front) || strings.Contains(r.out.String(), "Look at it") {
				t.Errorf("it says too much: %s\n%s", err, r.out)
			}
		})
	}
}

// TestAProgramInGoOnThisMachine: it is built for this machine, whatever the player builds otherwise, and what Go
// leaves behind when it is broken off, or told to, goes with the run. The program lies in a folder that a later run
// knows for one of its own.
func TestAProgramInGoOnThisMachine(t *testing.T) {
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": `package main

import (
	"fmt"
	"os"
	"path/filepath"

	delivery "github.com/oduvan/simgit-delivery-go"
)

func main() {
	_, err := os.Stat(filepath.Join(filepath.Dir(os.Args[0]), "..", "` + mark + `"))
	fmt.Println("the mark:", err)
	delivery.Run()
}
`})
	r.Env = append(r.Env, "GOOS=plan9", "GOARCH=386", "GOFLAGS=-work")
	r.Start.Until = ptr(int64(5))
	if s, err := r.run(context.Background()); err != nil || s.Ended != Finished {
		t.Errorf("it ends with %+v, %v", s, err)
	}
	if !strings.HasPrefix(r.err.String(), "Building main.go\n") {
		t.Errorf("nobody is told what takes so long: %q", r.err)
	}
	r.shows("the mark: <nil>")
}

func TestAProgramInGoThatEnds(t *testing.T) {
	for body, errs := range map[string]int{"panic(\"the plan has a hole\")": 1, "println(\"done\")": 0} {
		r := tryGo(t, "waits for nobody", "main.go", map[string]string{"go.mod": plainMod, "main.go": "package main\n\nfunc main() { " + body + " }\n"})
		s, err := r.run(context.Background())
		if err != nil || s.Ended != Crashed || s.Programs[0].Errors != errs {
			t.Errorf("%s: the run ends with %+v, %v", body, s, err)
		}
		if said := strings.HasSuffix(s.Why, "delivery.Run() has to be the last line of main"); said != (errs == 0) {
			t.Errorf("%s: it ended because %s", body, s.Why)
		}
	}
}

// TestAProgramInGoForADebugger starts it as the CLI says, and as a debugger does.
func TestAProgramInGoForADebugger(t *testing.T) {
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": "package main\n\nimport ... // it is not whole yet"})
	r.Debug, r.Start.Until = true, ptr(int64(5))
	built := make(chan error, 1)
	go func() {
		for !strings.Contains(r.out.String(), "DELIVERY_SOCKET=") {
			time.Sleep(10 * time.Millisecond)
		}
		if err := os.WriteFile(r.Programs[0].File, []byte(waits), 0o600); err != nil {
			built <- err
			return
		}
		find := func(what string) string {
			return regexp.MustCompile(what + `(.+)\n`).FindStringSubmatch(r.out.String())[1]
		}
		program := filepath.Join(r.home, "debugged.exe") // Windows starts nothing without this ending
		build := exec.Command(r.Go, slices.Concat([]string{"build", "-o", program, "-gcflags=all=-N -l"}, strings.Fields(find(`the build flags +`)), []string{"."})...)
		build.Dir, build.Env = find(`the folder +`), append(os.Environ(), "GOWORK=off")
		if out, err := build.CombinedOutput(); err != nil {
			built <- errors.New(string(out))
			return
		}
		cmd := exec.Command(program)
		cmd.Env = append(os.Environ(), "DELIVERY_SOCKET="+find(`DELIVERY_SOCKET=`))
		built <- cmd.Run()
	}()
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	s, err := r.run(ctx)
	if err := <-built; err != nil {
		t.Fatal(err)
	}
	if err != nil || s.Ended != Finished {
		t.Errorf("the run ends with %+v, %v", s, err)
	}
	r.shows("tick 0     it is here\n")
	if strings.Contains(r.out.String(), "PYTHON") {
		t.Errorf("it speaks of Python:\n%s", r.out)
	}
}

func TestARunnerWithoutTheGoLibrary(t *testing.T) {
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": waits})
	r.Env = append(r.Env, "FAKE_LIBRARY=")
	if _, err := r.run(context.Background()); err == nil || !strings.Contains(err.Error(), "brings no library for programs in Go") {
		t.Errorf("the run ends with %v", err)
	}
}

// TestCtrlCWhileGoIsAtWork reaches Go too, which then removes what it began.
func TestCtrlCWhileGoIsAtWork(t *testing.T) {
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": waits})
	r.Go = r.Runner
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		for !strings.Contains(r.err.String(), "go: downloading go1.99 (here)\n") {
			time.Sleep(10 * time.Millisecond)
		}
		stop()
	}()
	if _, err := r.run(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("the run ends with %v", err)
	}
	// Windows gives a Ctrl-C to every program of the terminal by itself, and it cannot be sent to one of them.
	if _, err := os.Stat(filepath.Join(r.home, "go-was-told")); err != nil && runtime.GOOS != "windows" {
		t.Error("Go was not told")
	}
}

// The player's Go runs what the player's go.mod names. It learns no access key.
func TestGoGetsNoKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Go of this test is a shell script")
	}
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": waits})
	script := filepath.Join(r.home, "go")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"key:$DELIVERY_KEY mine:$MINE\" >>\""+r.home+"/keys\"\nexec \""+r.Go+"\" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.Go, r.Start.Until, r.Env = script, ptr(int64(5)), append(r.Env, "MINE=kept")
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	keys, _ := os.ReadFile(filepath.Join(r.home, "keys"))
	if lines := strings.Split(strings.TrimSpace(string(keys)), "\n"); len(lines) < 3 || slices.ContainsFunc(lines, func(l string) bool { return l != "key: mine:kept" }) {
		t.Errorf("Go is told\n%s", keys)
	}
}

// A folder of a killed run goes away with the next run in Go. That nothing is left at all is checked by tryGo.
func TestARunRemovesWhatAKilledOneLeft(t *testing.T) {
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": waits})
	folder, old := filepath.Join(os.TempDir(), front+"old"), time.Now().Add(-2*forgotten)
	if err := errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(filepath.Join(folder, mark), nil, 0o600), os.Chtimes(folder, old, old)); err != nil {
		t.Fatal(err)
	}
	r.Start.Until = ptr(int64(5))
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// What the CLI says for a debugger can be typed, also where the temporary files are in a folder with a space. With the file for the
// editor alone Go builds the program too.
func TestTheBuildFlagsInAFolderWithASpace(t *testing.T) {
	r := tryGo(t, "plays", "main.go", map[string]string{"go.mod": plainMod, "main.go": waits})
	folder := filepath.Join(r.home, "my files")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", folder)
	t.Setenv("TMP", folder) // on Windows
	r.Debug = true
	// So an editor reads a value: one quote at each end goes away. The program for Go in VS Code does it, for example.
	unquoted := func(value string) string {
		return strings.Trim(value, `"'`)
	}
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	go func() {
		for ctx.Err() == nil && !strings.Contains(r.out.String(), "DELIVERY_SOCKET=") {
			time.Sleep(10 * time.Millisecond)
		}
		defer stop()
		values, err := os.ReadFile(filepath.Join(filepath.Dir(r.Programs[0].File), ".delivery", "debug.env"))
		if err != nil {
			t.Error(err)
			return
		}
		read := strings.Split(strings.TrimSpace(string(values)), "\n")
		for i, one := range read {
			name, value, _ := strings.Cut(one, "=")
			read[i] = name + "=" + unquoted(value)
		}
		build := exec.CommandContext(ctx, r.Go, "build", "-o", filepath.Join(r.home, "debugged.exe"), ".")
		build.Dir, build.Env = filepath.Dir(r.Programs[0].File), append(os.Environ(), read...)
		if out, err := build.CombinedOutput(); err != nil {
			t.Errorf("with %s Go says %v:\n%s", values, err, out)
		}
	}()
	_, _ = r.run(ctx) // it is stopped once it has said how to start the program
	if !regexp.MustCompile(`the build flags   '-modfile=.*my files.*1\.mod' -mod=readonly\n`).MatchString(r.out.String()) {
		t.Errorf("it says\n%s", r.out)
	}
}

func TestWhatAKilledRunLeft(t *testing.T) {
	dir, old := t.TempDir(), time.Now().Add(-2*forgotten)
	for _, name := range []string{front + "old", front + "new", front + "bot", "delivery-41-other"} {
		folder := filepath.Join(dir, name)
		if err := errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(filepath.Join(folder, "main"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		if name != front+"bot" { // that one is the player's own
			_ = os.WriteFile(filepath.Join(folder, mark), nil, 0o600)
		}
		if name != front+"new" {
			_ = os.Chtimes(folder, old, old)
		}
	}
	forget(dir, time.Now().Add(-forgotten))
	left, _ := os.ReadDir(dir)
	if len(left) != 3 || left[0].Name() != "delivery-41-other" || left[1].Name() != front+"bot" || left[2].Name() != front+"new" {
		t.Errorf("there is still %v", left)
	}
}
