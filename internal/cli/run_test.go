package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/localrun/fakes"
)

func TestMain(m *testing.M) {
	if status, played := fakes.Play(); played {
		os.Exit(status)
	}
	pause = 0
	os.Exit(m.Run())
}

// atHome is a player with programs in a folder, at a server whose runner is this very test.
type atHome struct {
	*player
	code string // the folder of the programs
	home string // where the runner of this run leaves its marks
	self string
}

func newAtHome(t *testing.T, runner string) *atHome {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runners/this" {
			_, _ = w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/runners" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"there is no such route"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(deliveryapi.Runners{Rules: 14, Commit: "c0mm1t", Files: []deliveryapi.RunnerFile{
			{Os: runtime.GOOS, Arch: runtime.GOARCH, Address: "/runners/this", Size: int64(len(data)), Sha256: hex.EncodeToString(sum[:])}}})
	}))
	t.Cleanup(server.Close)
	h := &atHome{code: t.TempDir(), home: t.TempDir(), self: self}
	h.player = &player{t: t, env: map[string]string{"DELIVERY_SERVER": server.URL}, dir: t.TempDir(), ctx: t.Context()}
	t.Setenv("FAKE_RUNNER", runner)
	t.Setenv("FAKE_HOME", h.home)
	t.Setenv("FAKE_PYTHON", "3 14")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	return h
}

// has writes a program that does something, and returns its path.
func (h *atHome) has(name, does string) string {
	h.t.Helper()
	file := filepath.Join(h.code, filepath.FromSlash(name))
	_ = os.MkdirAll(filepath.Dir(file), 0o700)
	if err := os.WriteFile(file, []byte(does), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return file
}

// told is what the runner was told.
func (h *atHome) told() (start deliveryapi.RunnerStart) {
	h.t.Helper()
	text, err := os.ReadFile(filepath.Join(h.home, "start.json"))
	if err == nil {
		err = json.Unmarshal(text, &start)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return start
}

// TestALocalRun is done by somebody who never signed in.
func TestALocalRun(t *testing.T) {
	h := newAtHome(t, "plays")
	file := h.has("main.py", "say hello")
	run := []string{"run", file, "--new", "--ticks", "60", "--python", h.self}
	out, note, number := h.types(run...)
	if number != Worked || !strings.Contains(note, "Downloading the runner") {
		t.Fatalf("it ends with %d: %s\n%s", number, note, out)
	}
	for _, line := range []string{"Local run · a new city · seed 7 · rules version 14\n", "hello\n", "tick 37    car 1: go_to 99   refused: no_route.",
		"The run ended at tick 41: it reached its last tick.\n", "main.py  main            2        1       1  1_000\n"} {
		if !strings.Contains(out, line) {
			t.Errorf("the output lacks %q:\n%s", line, out)
		}
	}
	if len(h.opened) != 0 {
		t.Errorf("the browser opened %q, and nobody asked for it", h.opened)
	}
	start := h.told()
	want := deliveryapi.Settings{Solo: true, Size: "medium", Demand: "normal", FuelAndService: "normal", StartingCash: 5000}
	if start.Settings != want || *start.Until != 60 || start.Seed != nil || start.Speed != nil || start.Paused != nil || start.Port != nil {
		t.Errorf("without options the runner is told %+v", start)
	}

	// The second time nothing is downloaded, and every option arrives.
	out, note, number = h.types(append(run, "--seed", "18446744073709551615", "--speed", "full", "--paused", "--port", "8123", "--open", "--quiet",
		"--size", "small", "--demand", "high", "--fuel-and-service", "harsh", "--starting-cash", "900", "--company", "Red Line")...)
	if number != Worked || strings.Contains(note, "Downloading") || strings.Contains(out, "go_to") || len(h.opened) != 1 {
		t.Errorf("it ends with %d: %s\n%s\nThe browser opened %q", number, note, out, h.opened)
	}
	start = h.told()
	want = deliveryapi.Settings{Solo: true, Size: "small", Demand: "high", FuelAndService: "harsh", StartingCash: 900}
	if start.Settings != want || *start.Seed != "18446744073709551615" || *start.Speed != 0 || !*start.Paused || *start.Port != 8123 || start.Programs[0].CompanyName != "Red Line" {
		t.Errorf("with every option the runner is told %+v", start)
	}
}

func TestALocalRunAsData(t *testing.T) {
	h := newAtHome(t, "plays")
	out, _, number := h.types("run", h.has("main.py", "say hello"), "--new", "--ticks", "60", "--python", h.self, "--json")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var last struct {
		Type, Ended, Fingerprint string
		Tick                     int64
		Programs                 []struct{ Cash, Commands, Refused int64 }
	}
	for _, line := range lines {
		if err := json.Unmarshal([]byte(line), &last); err != nil && !strings.Contains(line, "no message") {
			t.Errorf("a line is no JSON: %s", line)
		}
	}
	if number != Worked || last.Type != "summary" || last.Ended != "finished" || last.Fingerprint != "f1n6e2" || last.Tick != 41 || last.Programs[0].Cash != 1000 || last.Programs[0].Refused != 1 {
		t.Errorf("it ends with %d, and the last line is %s", number, lines[len(lines)-1])
	}
}

func TestTheNumberOfALocalRun(t *testing.T) {
	for _, c := range []struct {
		runner, program string
		number          int
		out, note       string
	}{
		{"waits for nobody", "crash 3", ProgramEnded, "main.py ended with the status 3", ""},
		{"refuses", "wait", BadLine, "", "the seed must be a"},
		{"cannot", "wait", Broke, "", "the disk is full"},
		{"is gone", "wait", Broke, "", "the runner ended by itself"},
	} {
		h := newAtHome(t, c.runner)
		out, note, number := h.types("run", h.has("main.py", c.program), "--new", "--python", h.self)
		if number != c.number || !strings.Contains(out, c.out) || !strings.Contains(note, c.note) {
			t.Errorf("%s, %s: it ends with %d and says %q, %q", c.runner, c.program, number, out, note)
		}
		if ended := strings.Contains(out, "The run ended"); ended != (c.number == ProgramEnded) {
			t.Errorf("%s, %s: there is a summary: %t", c.runner, c.program, ended)
		}
	}
	h := newAtHome(t, "plays")
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(time.Second, stop)
	h.ctx = ctx
	if out, note, number := h.types("run", h.has("main.py", "wait"), "--new", "--python", h.self); number != Stopped || !strings.Contains(out, "you stopped it") || strings.Contains(note, "delivery:") {
		t.Errorf("Ctrl-C ends a run with %d, %q, %q", number, out, note)
	}
}

// TestARunToDebug starts nothing: the runner of this test would wait for a program for ever.
func TestARunToDebug(t *testing.T) {
	h := newAtHome(t, "waits for nobody")
	out, note, number := h.types("run", h.has("main.py", "crash 3"), "--new", "--ticks", "5", "--python", h.self, "--debug")
	if number != Worked || !strings.Contains(out, "DELIVERY_SOCKET=tcp://") {
		t.Errorf("it ends with %d: %s%s", number, note, out)
	}
}

func TestARunThatCannotStart(t *testing.T) {
	h := newAtHome(t, "plays")
	good, notes := h.has("main.py", "wait"), h.has("notes.txt", "")
	for _, c := range []struct {
		number int
		words  string
		args   []string
	}{
		{BadLine, "name the file of your program", []string{}},
		{BadLine, "there is no file", []string{h.code + "/nothing.py", "--new"}},
		{BadLine, "there is no file", []string{h.code, "--new"}},
		{BadLine, "its name ends with neither .py nor .go", []string{notes, "--new"}},
		{BadLine, "there is no file", []string{good, "--with", "nothing.py", "--new"}},
		{BadLine, "too much", []string{good, good, "--new"}},
		{NoStart, "say where the run starts", []string{good}},
		{NoStart, "cannot start from a live city yet", []string{good, "--from", "riverton"}},
		{NoStart, "cannot start from a live city yet", []string{good, "--from", "riverton", "--at", "3380"}},
		{BadLine, "size must be one of small, medium, large", []string{good, "--new", "--size", "huge"}},
		{BadLine, "starting_cash must be a whole number", []string{good, "--new", "--starting-cash", "much"}},
		{BadLine, "--ticks must be a whole number", []string{good, "--new", "--ticks", "-4"}},
		{BadLine, `--speed must be a whole number, and not "fast"`, []string{good, "--new", "--speed", "fast"}},
		{BadLine, "--port must be a whole number", []string{good, "--new", "--port", "full"}},
		{BadLine, "--company stands there 2 times, and the run has 1 program", []string{good, "--new", "--company", "a", "--company", "b"}},
		{BadLine, "two companies cannot both have the name", []string{good, "--with", good, "--new", "--company", "a", "--company", "a"}},
		{Broke, "there is no no-such-python on this machine", []string{good, "--new", "--python", "no-such-python"}},
	} {
		h.fails(c.number, c.words, append([]string{"run"}, c.args...)...)
	}
	for says, words := range map[string]string{"3 9": "is Python 3.9, and your program needs 3.10 or newer", "2 12": "is Python 2.12", "hello": "does not say its version", "": "does not say its version"} {
		t.Setenv("FAKE_PYTHON", says)
		h.fails(Broke, words, "run", good, "--new", "--python", h.self)
	}
	if _, err := os.Stat(filepath.Join(h.home, "start.json")); err == nil {
		t.Error("a runner was started for a run that cannot be")
	}
}

// A runner and this CLI may be of versions that do not fit together: when an old runner was kept, or when the
// CLI was. The number says it, so that a script does not take it for a mistake in the line.
func TestARunnerThatDoesNotFit(t *testing.T) {
	h := newAtHome(t, "does not fit")
	run := []string{"run", h.has("main.py", "wait"), "--new", "--python", h.self}
	_, note, number := h.types(run...)
	if number != Unfit || !strings.Contains(note, "this needs version 9 ") || strings.Contains(note, "--offline") {
		t.Errorf("it ends with %d: %s", number, note)
	}
	if told := h.told().Tool; told == nil || *told != client.Tool {
		t.Errorf("the runner is told that this is %v", told)
	}
	h.fails(Unfit, "this needs version 9 ·[31mof the player API. That is the runner that was used last. A run without --offline gets the newest one", append(run, "--offline")...)
	out, _, number := h.types(append(run, "--json")...)
	if lines := strings.Split(strings.TrimSpace(out), "\n"); number != Unfit || !strings.HasSuffix(lines[len(lines)-1], `"error":"this needs version 9 ·[31mof the player API"}`) || !strings.Contains(lines[len(lines)-1], `"code":"tool_too_new"`) {
		t.Errorf("as data it ends with %d: %s", number, out)
	}

	// Another runner does not help a CLI that is too old.
	h = newAtHome(t, "is newer")
	run[1] = h.has("main.py", "wait")
	h.fails(Unfit, "the game needs version 9 or a newer one", run...)
	if _, note, number := h.types(append(run, "--offline")...); number != Unfit || strings.Contains(note, "--offline") {
		t.Errorf("a CLI that is too old ends with %d: %s", number, note)
	}
}

// TestALocalRunInGo needs no Python, and the run of a program in Python needs no Go.
func TestALocalRunInGo(t *testing.T) {
	h := newAtHome(t, "plays")
	library := t.TempDir()
	if err := fakes.Library(library); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LIBRARY", library)
	h.has("cars/go.mod", "module cars\n\ngo 1.24\n")
	main := "package main\n\nimport delivery \"github.com/oduvan/simgit-delivery-go\"\n\nfunc main() {\n\tprintln(\"here\")\n\tdelivery.Run()\n}\n"
	file, old := h.has("cars/main.go", main), h.has("old.py", "say hello")
	out, note, number := h.types("run", file, "--new", "--ticks", "5", "--python", "no-such-python")
	if number != Worked || !strings.Contains(note, "here\n") || !strings.Contains(out, "main.go  main") {
		t.Fatalf("it ends with %d: %s\n%s", number, note, out)
	}
	h.fails(Broke, "there is no no-such-python on this machine", "run", file, "--with", old, "--new", "--python", "no-such-python")
	if _, note, number := h.types("run", old, "--new", "--ticks", "5", "--python", h.self, "--go", "no-such-go"); number != Worked {
		t.Errorf("without a program in Go it ends with %d: %s", number, note)
	}

	h.has("cars/main.go", main+"\nfunc (")
	h.fails(ProgramEnded, "main.go does not build:\n# cars\n"+filepath.FromSlash("./main.go:10:"), "run", file, "--new")
	out, _, number = h.types("run", file, "--new", "--json")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var last struct{ Error string }
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || number != ProgramEnded || !strings.Contains(last.Error, filepath.FromSlash("./main.go:10:")) {
		t.Errorf("as data it ends with %d, and the last line is %s", number, lines[len(lines)-1])
	}
}

func TestTheGoOfALocalRun(t *testing.T) {
	h := newAtHome(t, "plays")
	file := h.has("main.go", "package main")
	h.fails(Broke, "there is no no-such-go on this machine, and your program needs Go 1.24 or newer", "run", file, "--new", "--go", "no-such-go")
	for says, words := range map[string]string{"go1.23.9": "is Go 1.23.9, and your program needs 1.24 or newer", "go1.9": "is Go 1.9", "hello": "does not say its version", "": "does not say its version", "go1.27.4!": "does not say its version"} {
		t.Setenv("FAKE_GO", says)
		h.fails(Broke, words, "run", file, "--new", "--go", h.self)
	}
	t.Setenv("FAKE_GO", "go1.24")
	if path, err := golang(t.Context(), h.self, os.Environ()); err != nil || path != h.self {
		t.Errorf("the oldest Go that will do is taken as %q, %v", path, err)
	}
	for said, want := range map[string]string{"go1.27.4\n": "go1.27.4", "devel go1.29-0a1b2c3 Fri Dec 25 10:00:00 2026 +0000 linux/arm64": "go1.29", "go1.25.1 X:synctest": "go1.25.1", "gofast": ""} {
		if is := goVersion(said); is != want {
			t.Errorf("%q is %q and not %q", said, is, want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	h.fails(Broke, "there is no go on this machine", "run", file, "--new")
}

// TestThePythonOfTheTerminal finds it by its usual name.
func TestThePythonOfTheTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link needs a right that not every user of Windows has")
	}
	h := newAtHome(t, "plays")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	run := []string{"run", h.has("main.py", "wait"), "--new", "--ticks", "5"}
	h.fails(Broke, "there is no python3 on this machine", run...)
	if err := os.Symlink(h.self, filepath.Join(bin, "python3")); err != nil {
		t.Fatal(err)
	}
	if _, note, number := h.types(run...); number != Worked {
		t.Errorf("it ends with %d: %s", number, note)
	}
}

func TestNamesOfSeveralPrograms(t *testing.T) {
	h := newAtHome(t, "plays")
	long := strings.Repeat("long", 40) + ".py"
	files := []string{h.has("new/main.py", "wait"), h.has("old/main.py", "wait"), h.has("careful.py", "wait"), h.has(long, "wait")}
	files = append(files, files[2])
	args := []string{"run", files[0], "--new", "--ticks", "5", "--python", h.self}
	for _, f := range files[1:] {
		args = append(args, "--with", f)
	}
	if _, note, number := h.types(args...); number != Worked {
		t.Fatalf("it ends with %d: %s", number, note)
	}
	start := h.told()
	var names, companies []string
	for _, p := range start.Programs {
		names, companies = append(names, p.Name), append(companies, p.CompanyName)
		if n := len([]rune(p.Name)); n > 100 {
			t.Errorf("the name %q has %d characters", p.Name, n)
		}
		if n := len([]rune(p.CompanyName)); n > 40 {
			t.Errorf("the company %q has %d characters", p.CompanyName, n)
		}
	}
	if !strings.HasSuffix(names[0], "new/main.py") || !strings.HasSuffix(names[1], "old/main.py") || names[2] != "careful.py" || names[4] != "careful.py 2" {
		t.Errorf("the programs are called %q", names)
	}
	if companies[0] != "main" || companies[1] != "main 2" || companies[2] != "careful" || companies[4] != "careful 2" {
		t.Errorf("the companies are called %q", companies)
	}
	if start.Settings.Solo {
		t.Error("a city of five companies is solo")
	}
	mine := strings.Repeat("my own ", 9) // too long for the game. It is the runner that says so
	if h.types("run", files[0], "--new", "--ticks", "5", "--python", h.self, "--company", mine); h.told().Programs[0].CompanyName != mine {
		t.Errorf("a company that was given a name is called %q", h.told().Programs[0].CompanyName)
	}
	for _, all := range [][]string{names, companies} {
		if slices.Sort(all); len(slices.Compact(all)) != 5 {
			t.Errorf("two of %q are the same", all)
		}
	}
}

func TestARunWithoutTheServer(t *testing.T) {
	h := newAtHome(t, "plays")
	run := []string{"run", h.has("main.py", "wait"), "--new", "--ticks", "5", "--python", h.self}
	h.fails(NoStart, "there is no runner on this machine yet", append(run, "--offline")...)
	if _, note, number := h.types(run...); number != Worked {
		t.Fatalf("it ends with %d: %s", number, note)
	}
	h.env["DELIVERY_SERVER"] = "http://127.0.0.1:1"
	h.fails(NoStart, "With --offline a run uses the one that is on this machine", run...)
	if out, note, number := h.types(append(run, "--offline")...); number != Worked || !strings.Contains(note, "Using the runner that was used last, on "+time.Now().Format(time.DateOnly)+": rules version 14.") {
		t.Errorf("offline it ends with %d: %s%s", number, note, out)
	}
}

func TestTheRunnersOnThisMachine(t *testing.T) {
	h := newAtHome(t, "plays")
	if out := h.works("runner", "list"); !strings.Contains(out, "There is no runner on this machine") {
		t.Errorf("no runner: %q", out)
	}
	if out := h.works("runner", "list", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("no runner, as data: %q", out)
	}
	_ = os.MkdirAll(filepath.Join(h.dir, "runners"), 0o700)
	end := map[bool]string{true: ".exe", false: ""}[runtime.GOOS == "windows"]
	for i, commit := range []string{"old", "new"} {
		file := filepath.Join(h.dir, "runners", fmt.Sprintf("runner-%d-%s-%s-%s%s", 1300+i, commit, runtime.GOOS, runtime.GOARCH, end))
		_ = os.WriteFile(file, make([]byte, 1_250_000), 0o700)
		when := time.Date(2026, 12, 20+i, 12, 0, 0, 0, time.Local)
		_ = os.Chtimes(file, when, when)
	}
	if out := h.works("runner", "list"); out != "rules  commit  used last     size\n1_301  new     2026-12-21  1.2 MB\n1_300  old     2026-12-20  1.2 MB\n" {
		t.Errorf("the list is\n%s", out)
	}
	if out := h.works("runner", "clean"); !strings.HasPrefix(out, "Removed:\n") || !strings.Contains(out, "old") || strings.Contains(out, "new") {
		t.Errorf("clean says\n%s", out)
	}
	if out := h.works("runner", "clean"); !strings.Contains(out, "Nothing to remove.") {
		t.Errorf("clean says\n%s", out)
	}
	for _, args := range [][]string{{"runner"}, {"runner", "burn"}, {"runner", "list", "clean"}} {
		h.fails(BadLine, "it is typed like this: delivery runner list|clean", args...)
	}
}
