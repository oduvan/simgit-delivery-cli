package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

const (
	statusRoute = "POST /api/cities/3/operations/code_status"
	checkRoute  = "POST /api/cities/3/operations/check_code"
)

func n(v int64) *int64 { return &v }

// TestHowTheCodeDoes shows every state of a program.
func TestHowTheCodeDoes(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	if out := p.works("code", "status"); out != "No repository is connected to this company. Connect one on the website: "+g.URL+"\n" {
		t.Errorf("without a repository it says %q", out)
	}
	for _, c := range []struct {
		s    deliveryapi.ProgramStatus
		want string
	}{
		{deliveryapi.ProgramStatus{State: "empty"}, "none yet · push a start file, and it runs"},
		{deliveryapi.ProgramStatus{State: "waiting", Version: n(2)}, "version 2 waits · it starts in a moment, or when its city wakes up"},
		{deliveryapi.ProgramStatus{State: "waiting", Version: n(2), Away: true}, "version 2 waits · the server cannot start programs just now, which is no fault of your code; it starts as soon as the server can"},
		{deliveryapi.ProgramStatus{State: "waiting", Version: n(2), NoRoom: true}, "version 2 waits · too many programs run on the server, and it starts as soon as there is a place"},
		{deliveryapi.ProgramStatus{State: "running", Version: n(31), Since: n(3310)}, "version 31 runs since tick 3_310 · no error since then"},
		{deliveryapi.ProgramStatus{State: "running", Version: n(31), Since: n(0), ErrorsSince: 1}, "version 31 runs since tick 0 · 1 error since then"},
		{deliveryapi.ProgramStatus{State: "running", Version: n(31), Since: n(0), ErrorsSince: 1200}, "version 31 runs since tick 0 · 1_200 errors since then"},
		{deliveryapi.ProgramStatus{State: "crashed", Version: n(1), Crashes: 1, FirstCrash: n(5), NextStart: n(9)}, "version 1 stopped by itself · it starts again at tick 9"},
		{deliveryapi.ProgramStatus{State: "broken", Version: n(1), Crashes: 4, FirstCrash: n(5), NextStart: n(90)}, "version 1 keeps crashing: 4 times in a row since tick 5 · it starts again at tick 90"},
		{deliveryapi.ProgramStatus{State: "broken", Version: n(1), Crashes: 4, FirstCrash: n(5)}, "version 1 keeps crashing: 4 times in a row since tick 5 · it starts again just now"},
		{deliveryapi.ProgramStatus{State: "frozen\x1b[31m", Version: n(1)}, "frozen·[31m version 1"},
	} {
		c.s.Repository, c.s.Language, c.s.Errors = "ana-k/cars", "python", []deliveryapi.ProgramError{}
		g.set(statusRoute, data([]deliveryapi.ProgramStatus{c.s}))
		if out := p.works("code", "status"); out != "ana-k/cars · Python\n  Program  "+c.want+"\n" {
			t.Errorf("%s: it says\n%s", c.s.State, out)
		}
		if out := p.works("status"); !strings.Contains(out, "Code ") || !strings.Contains(out, "ana-k/cars") || !strings.Contains(out, c.want+"\n") {
			t.Errorf("%s: status says\n%s", c.s.State, out)
		}
	}
}

func TestARefusedPushAndErrors(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	trace := "Traceback (most recent call last):\n  File \"main.py\", line 61, in next_job\nIndexError: list index \x1b[31mout of range\n"
	errs := []deliveryapi.ProgramError{
		{Version: 31, Tick: 3296, Count: 3, File: ptr("main.py"), Line: n(61), Text: trace, During: ptr("car 1 is free (arrived)"), Before: []string{"no open orders", "picking"}},
		{Version: 30, Tick: 3000, Count: 1, Text: "The program ended with the status 1.", Ends: true, Before: []string{}},
	}
	for range 3 {
		errs = append(errs, deliveryapi.ProgramError{Version: 29, Tick: 1, Count: 1, File: ptr("plan.py"), Text: "KeyError: 'a'", Before: []string{}})
	}
	one := deliveryapi.ProgramStatus{ID: "1", Repository: "ana-k/cars", Language: "python", Branch: ptr("main"), State: "running", Version: n(31), Since: n(3310), Errors: errs,
		Push: &deliveryapi.Push{Version: 32, Commit: "0123456789abcdef", State: "refused", File: ptr("main.py"), Line: n(12), Why: ptr("invalid syntax")}}
	other := deliveryapi.ProgramStatus{ID: "2", Repository: "ana-k/new", Language: "go", State: "empty", Trouble: ptr("The game may not read it."), Errors: []deliveryapi.ProgramError{},
		Push: &deliveryapi.Push{Version: 1, Commit: "ab", State: "empty"}}
	answer := data([]deliveryapi.ProgramStatus{one, other})
	g.set(statusRoute, answer)
	const head = `ana-k/cars · Python · branch main
  Program      version 31 runs since tick 3_310 · no error since then
  Newest push  version 32 · refused · commit 0123456
  Why          main.py, line 12: invalid syntax
  Errors, the newest first
    tick 3_296 · version 31 · while handling: car 1 is free (arrived) · 3 times
`
	const tail = `
ana-k/new · Go
  Program      none yet · push a start file, and it runs
  Trouble      The game may not read it.
  Newest push  version 1 · there is no program in it · commit ab
`
	if out := p.works("code", "status"); out != head+`      main.py, line 61: IndexError: list index ·[31mout of range
    tick 3_000 · version 30
      The program ended with the status 1.
    tick 1 · version 29
      plan.py: KeyError: 'a'
    And 2 more. All of them, in full: --errors
`+tail {
		t.Errorf("it says\n%s", out)
	}
	out := p.works("code", "status", "--errors")
	if !strings.HasPrefix(out, head+`      main.py, line 61
      Traceback (most recent call last):
        File "main.py", line 61, in next_job
      IndexError: list index ·[31mout of range
      printed just before:
        no open orders
        picking
    tick 3_000 · version 30
      The program ended with the status 1.
`) || strings.Count(out, "plan.py") != 3 || !strings.HasSuffix(out, tail) {
		t.Errorf("in full it says\n%s", out)
	}
	if out := p.works("code", "status", "--json"); out != answer+"\n" {
		t.Errorf("as data it is %s", out)
	}
	if out := p.works("status"); !strings.Contains(out, "no error since then · the newest push was refused\n") || !strings.Contains(out, "ana-k/new") {
		t.Errorf("status says\n%s", out)
	}
	var all struct {
		Code []deliveryapi.ProgramStatus `json:"code"`
	}
	if err := json.Unmarshal([]byte(p.works("status", "--json")), &all); err != nil || len(all.Code) != 2 {
		t.Errorf("status as data holds %d programs: %v", len(all.Code), err)
	}
}

// TestAnErrorInOneLine says what went wrong. Python prints that last, and Go first.
func TestAnErrorInOneLine(t *testing.T) {
	for text, want := range map[string]string{
		"Traceback (most recent call last):\n  File \"main.py\", line 1\nKeyError: 'a'": "KeyError: 'a'",
		"panic: no road\n\ngoroutine 1 [running]:\nmain.main(...)\n\tmain.go:9":         "panic: no road",
		"fatal error: stack overflow\n\ngoroutine 1 [running]:\n\tmain.go:9":            "fatal error: stack overflow",
		"The program ended by itself.":                                                  "The program ended by itself.",
		"":                                                                              "",
	} {
		if got := inShort(text); got != want {
			t.Errorf("it says %q, and not %q", got, want)
		}
	}
	g := newGame(t)
	p := signedIn(t, g)
	g.set(statusRoute, data([]deliveryapi.ProgramStatus{{ID: "1", Repository: "ana-k/cars", Language: "go", State: "crashed", Errors: []deliveryapi.ProgramError{
		{Version: 1, Tick: 5, Count: 1, File: ptr("main.go"), Line: n(9), Text: "panic: no road\n\ngoroutine 1 [running]:\nmain.main(...)\n\tmain.go:9\n", Before: []string{}}}}}))
	if out := p.works("code", "status"); !strings.Contains(out, "      main.go, line 9: panic: no road\n") || strings.Contains(out, "goroutine") {
		t.Errorf("it says\n%s", out)
	}
}

// folder makes a folder with files.
func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCheckingCode(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set(checkRoute, `{"accepted":true}`)
	dir := folder(t, map[string]string{"main.py": "import roads.plan\n", "roads/plan.py": "дорога = 1\n", "README.md": "cars", ".hidden.py": "no", ".git/hook.py": "no",
		"venv/pyvenv.cfg": "", "venv/lib/x.py": "no", "node_modules/a/b.py": "no", "__pycache__/c.py": "no", "data.csv": "1"})
	if err := os.Symlink(filepath.Join(dir, "main.py"), filepath.Join(dir, "link.py")); err != nil {
		t.Log("this system makes no links:", err)
	}
	sees := func(want ...any) {
		t.Helper()
		if seen := g.last(); len(seen) != 1 || seen[0].method+" "+seen[0].path != checkRoute || !reflect.DeepEqual(seen[0].body, map[string]any{"files": want}) {
			t.Errorf("the server sees %+v, and not %v", seen, want)
		}
	}
	file := func(name, text string) any { return map[string]any{"name": name, "text": text} }
	whole := []any{file("main.py", "import roads.plan\n"), file("roads/plan.py", "дорога = 1\n")}
	if out := p.works("code", "check", dir); out != "accepted: a push of this code would run\n" {
		t.Errorf("it says %q", out)
	}
	sees(whole...)
	t.Chdir(dir)
	p.works("code", "check")
	sees(whole...)
	p.works("code", "check", "roads/plan.py")
	sees(file("plan.py", "дорога = 1\n"))

	// The number says it too, for a program.
	g.set(checkRoute, `{"accepted":false,"file":"main.py","line":3,"why":"invalid \u001b[31msyntax"}`)
	if out, complaint, number := p.types("code", "check"); number != Refused || out != "it would be refused: main.py, line 3: invalid ·[31msyntax\n" || complaint != "" {
		t.Errorf("a refusal ends with %d and says %q %q", number, out, complaint)
	}
	if out, _, number := p.types("code", "check", "--json"); number != Refused || out != `{"accepted":false,"file":"main.py","line":3,"why":"invalid \u001b[31msyntax"}`+"\n" {
		t.Errorf("a refusal as data ends with %d: %s", number, out)
	}
	g.last()

	p.fails(BadLine, "cannot be read", "code", "check", "nowhere")
	p.fails(BadLine, "too much", "code", "check", ".", "python", "main.py")
	p.fails(BadLine, "language must be one of python, go", "code", "check", ".", "cobol")
	p.fails(BadLine, "there is no code in", "code", "check", folder(t, map[string]string{"README.md": ""}))
	p.fails(BadLine, "not UTF-8", "code", "check", folder(t, map[string]string{"main.py": "\xff"}))
	p.fails(BadLine, "larger than 1 MB", "code", "check", folder(t, map[string]string{"a.py": strings.Repeat("x", 600_000), "b.py": strings.Repeat("x", 600_000)}))
	big := filepath.Join(folder(t, map[string]string{"main.py": strings.Repeat("x", 1<<20+1)}), "main.py")
	p.fails(BadLine, "larger than 1 MB", "code", "check", big)
	p.fails(BadLine, "has no --files", "code", "check", "--files", "x")
	if seen := g.last(); len(seen) != 0 {
		t.Errorf("the server was asked all the same: %+v", seen)
	}
	if out := p.works("help", "code"); !strings.Contains(out, "delivery code check [folder] [language]") || !strings.Contains(out, "one file") || !strings.Contains(out, "--errors") {
		t.Errorf("the help says\n%s", out)
	}
}

// TestCheckingGoCode: what a Go program needs to build is sent, and nothing else.
func TestCheckingGoCode(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set(checkRoute, `{"accepted":true}`)
	const text = "package main\n\n//go:embed plan.txt \"web\" all:data/*.csv \"all:my \\\"roads\\\".txt\" `your roads.txt`\nvar all embed.FS\n"
	files := map[string]string{"go.mod": "module x\n", "main.go": text, "main_test.go": "no", "lib/a.go": "package lib\n//go:embed b.txt\n",
		"lib/b.txt": "b", "b.txt": "no", "plan.txt": "p", "web/a/b.html": "h", "data/x.csv": "1", "data/x.txt": "no", `my "roads".txt`: "r", "your roads.txt": "r", "my": "no", "fast.s": "TEXT", "vendor/y/y.go": "no", "go.sum": "no"}
	whole := []string{"fast.s", "go.mod", "lib/a.go", "main.go", "data/x.csv", "lib/b.txt", `my "roads".txt`, "plan.txt", "web/a/b.html", "your roads.txt"}
	if runtime.GOOS == "windows" { // no file there has such a name
		delete(files, `my "roads".txt`)
		whole = slices.DeleteFunc(whole, func(name string) bool { return name == `my "roads".txt` })
	}
	dir := folder(t, files)
	sent := func(words ...string) (names []string, body map[string]any) {
		t.Helper()
		g.last()
		p.works(append([]string{"code", "check"}, words...)...)
		body = g.last()[0].body
		for _, f := range body["files"].([]any) {
			names = append(names, f.(map[string]any)["name"].(string))
		}
		return names, body
	}
	if got, body := sent(dir); !reflect.DeepEqual(got, whole) || body["language"] != nil {
		t.Errorf("the server gets %v in %v", got, body["language"])
	}
	// One file is never enough: the others in its folder are a part of the same program.
	if got, body := sent(filepath.Join(dir, "main.go"), "--language", "go"); !reflect.DeepEqual(got, whole) || body["language"] != "go" {
		t.Errorf("of one file the server gets %v in %v", got, body["language"])
	}
	if got, _ := sent(filepath.Join(dir, "lib", "a.go")); !reflect.DeepEqual(got, []string{"a.go", "b.txt"}) {
		t.Errorf("of one file without a go.mod the server gets %v", got)
	}
}

// TestARestartThatCannotBe: the line is good, and the game says no. So it is a refusal, with its code.
func TestARestartThatCannotBe(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	if out := p.works("code", "restart"); out != "done\n" {
		t.Errorf("a restart says %q", out)
	}
	p.works("code", "restart", "ana-k/cars")
	if seen := g.last(); len(seen) != 2 || len(seen[0].body) != 0 || seen[1].body["repository"] != "ana-k/cars" {
		t.Errorf("the server sees %+v", seen)
	}
	const route = "POST /api/cities/3/operations/restart_code"
	g.set(route, `409 {"error":"there is no program to start","code":"no_program"}`)
	p.fails(Refused, "there is no program to start", "code", "restart")
	if out, _, number := p.types("code", "restart", "--json"); number != Refused || out != `{"code":"no_program","error":"there is no program to start"}`+"\n" {
		t.Errorf("as data it ends with %d: %s", number, out)
	}
	g.set(route, `404 {"error":"your company has no repository with that name"}`)
	p.fails(BadLine, "no repository with that name", "code", "restart", "x")
}
