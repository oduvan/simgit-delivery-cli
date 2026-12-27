package localrun

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/localrun/fakes"
)

func TestMain(m *testing.M) {
	if status, played := fakes.Play(); played {
		os.Exit(status)
	}
	os.Exit(m.Run())
}

func ptr[T any](v T) *T { return &v }

type tried struct {
	Config
	t        *testing.T
	home     string
	out, err *fakes.Screen
}

// try prepares a run of programs that do what the texts say.
func try(t *testing.T, runner string, programs ...string) *tried {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := &tried{t: t, home: t.TempDir(), out: &fakes.Screen{}, err: &fakes.Screen{}}
	r.Config = Config{Runner: self, Python: self, In: strings.NewReader(""), Out: r.out, Err: r.err}
	r.Env = append(os.Environ(), "FAKE_RUNNER="+runner, "FAKE_HOME="+r.home, "DELIVERY_KEY=dlv_secret",
		"GORACE=atexit_sleep_ms=0") // or every process of the race detector takes a second to end
	for i, does := range programs {
		folder := filepath.Join(r.home, "code"+strconv.Itoa(i+1))
		_ = os.Mkdir(folder, 0o700)
		file := filepath.Join(folder, "main.py")
		if err := os.WriteFile(file, []byte(does), 0o600); err != nil {
			t.Fatal(err)
		}
		name := []string{"main.py", "other.py", "a.py"}[i]
		r.Programs = append(r.Programs, Program{File: file, Name: name, Company: "Company " + strconv.Itoa(i+1)})
	}
	return r
}

// run runs it and checks that nothing is left behind.
func (r *tried) run(ctx context.Context) (Summary, error) {
	r.t.Helper()
	s, err := Run(ctx, r.Config)
	if _, left := os.Stat(filepath.Join(r.home, "runner-is-alive")); left == nil {
		r.t.Error("the runner was not ended in order")
	}
	return s, err
}

func (r *tried) shows(texts ...string) {
	r.t.Helper()
	for _, text := range texts {
		if !strings.Contains(r.out.String(), text) {
			r.t.Errorf("the output does not show %q:\n%s", text, r.out)
		}
	}
}

func faster(t *testing.T) {
	was := []time.Duration{starting, leaving, closing, settling}
	starting, leaving, closing, settling = 2*time.Second, 300*time.Millisecond, time.Second, 400*time.Millisecond
	t.Cleanup(func() { starting, leaving, closing, settling = was[0], was[1], was[2], was[3] })
}

func TestARunToItsLastTick(t *testing.T) {
	r := try(t, "plays", "wait")
	r.Start.Until = ptr(int64(1200))
	r.Start.Seed = ptr("7")
	opened := ""
	r.Open = func(address string) error { opened = address; return errors.New("no browser here") }
	s, err := r.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cash, owed := int64(1000), int64(0)
	want := Summary{Type: "summary", Ended: Finished, Why: "it reached its last tick", From: "a new city", Seed: "7", Rules: 14, Commit: "c0mm1t",
		Tick: 41, Fingerprint: "f1n6e2", Programs: []Count{{Name: "main.py", Company: "Company 1", Commands: 2, Refused: 1, Errors: 1, Cash: &cash, Owed: &owed}}}
	a, _ := json.Marshal(s)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Errorf("the summary is\n%s\nand not\n%s", a, b)
	}
	if !strings.Contains(opened, "/cities/1") || !strings.Contains(r.err.String(), "the browser does not open: no browser here") {
		t.Errorf("the browser got %q, and the player was told %q", opened, r.err)
	}
	r.shows("Local run · a new city · seed 7 · rules version 14\n", "Look at it: http://127.0.0.1:",
		"tick 0     car 1 is free (started)\n",
		"tick 0     car 1: go_to 14   \"near\"\n",
		"tick 37    car 1: go_to 99   refused: no_route. No road leads there.\n",
		"tick 37    | a\ntick 37    | b·[2J\n",
		"tick 38    car 9·[31m is free (started)\n",
		"tick 38    car 9: go_to ·[2J1   \"a·[31mb\"\n",
		"tick 39    car.fly {\"high\":true}\n")
	for _, never := range []string{"\x1b", "weather", "no message", "Traceback"} {
		if strings.Contains(r.out.String(), never) {
			t.Errorf("the output shows %q:\n%s", never, r.out)
		}
	}
	text := s.Text()
	for _, line := range []string{"The run ended at tick 41: it reached its last tick.\n", "seed 7 · rules version 14 · fingerprint f1n6e2\n",
		"program  company    commands  refused  errors   cash\n", "main.py  Company 1         2        1       1  1\u202f000\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("the summary lacks %q:\n%s", line, text)
		}
	}
	// The runner was told what the player chose, and the names.
	var start deliveryapi.RunnerStart
	told, _ := os.ReadFile(filepath.Join(r.home, "start.json"))
	if err := json.Unmarshal(told, &start); err != nil || *start.Until != 1200 || *start.Seed != "7" || start.Programs[0] != (deliveryapi.RunnerProgram{Name: "main.py", CompanyName: "Company 1"}) {
		t.Errorf("the runner was told %s, %v", told, err)
	}
}

func TestARunForAProgramThatReadsIt(t *testing.T) {
	r := try(t, "plays", "say hello")
	r.Start.Until, r.JSON = ptr(int64(5)), true
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(r.out.String()), "\n")
	if !strings.HasPrefix(lines[0], `{"type":"ready"`) || !slices.Contains(lines, `{"type":"weather","tick":38,"rain":true}`) {
		t.Errorf("the lines of the runner are not passed on as they are:\n%s", r.out)
	}
	if strings.Contains(r.out.String(), "hello") || !strings.Contains(r.err.String(), "hello") {
		t.Errorf("what a program prints must not be among the data:\n%s", r.out)
	}
}

func TestAQuietRun(t *testing.T) {
	r := try(t, "plays", "say hello")
	r.Start.Until, r.Quiet = ptr(int64(5)), true
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.shows("Local run", "hello")
	if strings.Contains(r.out.String(), "go_to") {
		t.Errorf("a quiet run tells everything:\n%s", r.out)
	}
}

func TestSeveralPrograms(t *testing.T) {
	r := try(t, "plays", "say one", "say two")
	r.Start.Until = ptr(int64(5))
	s, err := r.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Programs) != 2 || *s.Programs[1].Cash != 0 || *s.Programs[1].Owed != 1040 || s.Programs[0].Commands != 2 || s.Programs[1].Commands != 0 {
		t.Errorf("the summary is %+v", s)
	}
	r.shows("tick 0     main.py   car 1 is free", "other.py  two\n", "other.py  no end\n")
	if out := r.out.String(); !strings.HasPrefix(out[strings.Index(out, "one\n")-1:], "\none") {
		t.Errorf("the first program has the terminal for itself, without its name:\n%s", out)
	}
	if !strings.Contains(r.err.String(), "other.py  to the errors\n") {
		t.Errorf("the errors of the second program: %q", r.err)
	}
}

func TestWhatAProgramGets(t *testing.T) {
	r := try(t, "plays", "environment DELIVERY_SOCKET PYTHONPATH PYTHONHASHSEED PYTHONUNBUFFERED PYTHONSAFEPATH DELIVERY_KEY MINE")
	r.Env = append(r.Env, "PYTHONPATH=/my/own", "MINE=kept", "PYTHONHASHSEED=4")
	r.Start.Until = ptr(int64(5))
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.shows("DELIVERY_SOCKET=tcp://127.0.0.1:", "PYTHONPATH=/the/library"+string(os.PathListSeparator)+"/my/own.\n",
		"PYTHONHASHSEED=4.\n", "PYTHONUNBUFFERED=1.\n", "PYTHONSAFEPATH=1.\n", "DELIVERY_KEY=.\n", "MINE=kept.\n", "folder code1\n")
}

// TestEveryRunIsTheSame when the player says nothing about it: Python then orders a set of texts
// in one way.
func TestEveryRunIsTheSame(t *testing.T) {
	r := try(t, "plays", "environment PYTHONHASHSEED")
	r.Env = Without(r.Env, "PYTHONHASHSEED")
	r.Start.Until = ptr(int64(5))
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.shows("PYTHONHASHSEED=0.\n")
}

// until takes everything up to a line with these words.
type until struct{ words string }

func (u until) Write(p []byte) (int, error) {
	if strings.Contains(string(p), u.words) {
		return 0, errors.New("no space left")
	}
	return len(p), nil
}

func TestTheVeryLastLineIsLost(t *testing.T) {
	r := try(t, "plays", "wait")
	r.Start.Until, r.JSON, r.Out = ptr(int64(5)), true, until{"finished"}
	if s, err := r.run(context.Background()); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("%+v, %v", s, err)
	}
}

func TestNobodyInARunGetsTheKey(t *testing.T) {
	r := try(t, "plays", "wait")
	r.Start.Until, r.Env = ptr(int64(5)), append(r.Env, "FAKE_TELLS="+r.home)
	if _, err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"runner", "program"} {
		if key, err := os.ReadFile(filepath.Join(r.home, "key-of-"+part)); err != nil || string(key) != "" {
			t.Errorf("the %s got the key %q, %v", part, key, err)
		}
	}
}

func TestAnEnvironmentWithoutAKey(t *testing.T) {
	if got := Without([]string{"A=1", "DELIVERY_KEY=x", "delivery_key=y", "DELIVERY_KEYS=2"}, "DELIVERY_KEY"); strings.Join(got, " ") != "A=1 DELIVERY_KEYS=2" {
		t.Errorf("what is left is %q", got)
	}
	if got := Without([]string{"DELIVERY_KEY=x"}, "DELIVERY_KEY"); got == nil {
		t.Error("an empty environment is nil, and a program would get everything")
	}
}

// TestABrowserThatStays does not hold up the run: some openers end only with the browser.
func TestABrowserThatStays(t *testing.T) {
	was := opening
	opening = 200 * time.Millisecond
	defer func() { opening = was }()
	r := try(t, "plays", "wait")
	r.Start.Until = ptr(int64(5))
	closed := make(chan struct{})
	defer close(closed)
	r.Open = func(string) error { <-closed; return nil }
	began := time.Now()
	if s, err := r.run(context.Background()); err != nil || s.Ended != Finished || time.Since(began) > 10*time.Second {
		t.Errorf("after %v: %+v, %v", time.Since(began), s, err)
	}
}

// some is a disk with room for so many bytes.
type some struct {
	mu   sync.Mutex
	left int
}

func (s *some) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.left -= len(p); s.left < 0 {
		return 0, errors.New("no space left")
	}
	return len(p), nil
}

// TestARunWhoseOutputIsLost does not go on for nobody.
func TestARunWhoseOutputIsLost(t *testing.T) {
	for _, data := range []bool{false, true} {
		r := try(t, "plays", "wait")
		r.Out, r.JSON = &some{left: 250}, data
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := r.run(ctx); err == nil || !strings.Contains(err.Error(), "no space left") || ctx.Err() != nil {
			t.Errorf("as data %t: %v", data, err)
		}
		stop()
	}
}

func TestTheFirstProgramCanBeTypedTo(t *testing.T) {
	r := try(t, "plays", "ask")
	r.In = strings.NewReader("continue\n")
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for range 300 {
			if strings.Contains(r.out.String(), "you typed") {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		stop()
	}()
	if _, err := r.run(ctx); err != nil {
		t.Fatal(err)
	}
	r.shows("you typed continue\n")
}

func TestAProgramThatEnds(t *testing.T) {
	faster(t)
	for does, want := range map[string]string{
		"crash 3":       "main.py ended with the status 3. A program of the game never ends by itself",
		"crash 0":       "main.py ended. A program of the game never ends by itself",
		"crash-later 4": "main.py ended with the status 4.",
		"leave":         "main.py left the game and did not end.",
	} {
		r := try(t, "waits for nobody", does)
		s, err := r.run(context.Background())
		if err != nil || s.Ended != Crashed || !strings.HasPrefix(s.Why, want) {
			t.Errorf("%s: %+v, %v", does, s, err)
		}
	}
	r := try(t, "waits for nobody", "wait", "crash 5")
	if s, err := r.run(context.Background()); err != nil || !strings.HasPrefix(s.Why, "other.py ended with the status 5") {
		t.Errorf("the second program ends: %+v, %v", s, err)
	}
}

// TestTheLastWordOfAProgram: the error that ended a program is counted, though it comes after the
// program is gone, and the run does not wait for it longer than it takes.
func TestTheLastWordOfAProgram(t *testing.T) {
	was := settling
	settling = 20 * time.Second
	defer func() { settling = was }()
	r := try(t, "waits for nobody", "wait", "mistake")
	began := time.Now()
	s, err := r.run(context.Background())
	if err != nil || s.Ended != Crashed || !strings.HasPrefix(s.Why, "other.py ended with the status 1") {
		t.Fatalf("%+v, %v", s, err)
	}
	if s.Programs[0].Errors != 0 || s.Programs[1].Errors != 1 {
		t.Errorf("the errors of the two programs are %+v", s.Programs)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("the run took %v to end", took)
	}
}

// Only Go ends a program with 2 when it stops it. In another language 2 is what the program chose.
func TestAProgramInPythonThatEndsWithTwo(t *testing.T) {
	faster(t)
	s, err := try(t, "waits for nobody", "crash-later 2").run(context.Background())
	if err != nil || s.Ended != Crashed || s.Programs[0].Errors != 0 {
		t.Errorf("%+v, %v", s, err)
	}
}

// TestTheFirstEndCounts: while the last word of a program is on its way, another program may end
// or leave, and the player may press Ctrl-C.
func TestTheFirstEndCounts(t *testing.T) {
	was, before := settling, leaving
	defer func() { settling, leaving = was, before }()
	settling, leaving = 1500*time.Millisecond, time.Second
	for _, other := range []string{"crash-later 4", "leave"} {
		r := try(t, "waits for nobody", other, "crash 5")
		if s, err := r.run(context.Background()); err != nil || !strings.HasPrefix(s.Why, "other.py ended with the status 5") {
			t.Errorf("next to %q: %+v, %v", other, s, err)
		}
	}
	settling = 20 * time.Second
	r := try(t, "waits for nobody", "crash 5")
	ctx, stop := context.WithCancel(context.Background())
	time.AfterFunc(700*time.Millisecond, stop)
	began := time.Now()
	if s, err := r.run(ctx); err != nil || s.Ended != Stopped || time.Since(began) > 10*time.Second {
		t.Errorf("after Ctrl-C, in %v: %+v, %v", time.Since(began), s, err)
	}
}

// TestCtrlC stops runs whose programs behave in every way. Each must be over soon.
func TestCtrlC(t *testing.T) {
	faster(t)
	for _, does := range []string{"wait", "stubborn"} {
		r := try(t, "plays", does)
		ctx, stop := context.WithCancel(context.Background())
		time.AfterFunc(700*time.Millisecond, stop)
		began := time.Now()
		s, err := r.run(ctx)
		if err != nil || s.Ended != Stopped || s.Why != "you stopped it" || s.Tick != 41 {
			t.Errorf("%s: %+v, %v", does, s, err)
		}
		if took := time.Since(began); took > 4*time.Second {
			t.Errorf("%s: the run took %v to end", does, took)
		}
		if does == "stubborn" {
			pid, err := os.ReadFile(filepath.Join(r.home, "stubborn"))
			if err != nil {
				t.Fatal("the stubborn program never ran")
			}
			if runs(string(pid)) {
				t.Errorf("the stubborn program %s still runs", pid)
			}
		}
	}
}

func runs(pid string) bool {
	if runtime.GOOS == "windows" {
		out, _ := exec.Command("tasklist", "/FI", "PID eq "+pid).Output()
		return strings.Contains(string(out), pid)
	}
	return exec.Command("kill", "-0", pid).Run() == nil
}

func TestARunnerThatDoesNotDoItsPart(t *testing.T) {
	faster(t)
	for does, want := range map[string]string{
		"refuses":            "the seed must be a ·[31mnumber",
		"cannot":             "the disk is full",
		"ends at once":       "the runner ended before it had a city",
		"silent":             "the runner has no city after",
		"is from the future": "this runner says something else",
		"breaks":             "the city is broken",
		"is gone":            "the runner ended by itself",
	} {
		r := try(t, does, "wait")
		s, err := r.run(context.Background())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %+v, %v, want %q", does, s, err, want)
		}
		if errors.As(err, new(Unfit)) {
			t.Errorf("%s: the player is told that the two do not fit", does)
		}
		if bad := errors.As(err, new(BadStart)); bad != (does == "refuses") {
			t.Errorf("%s: the player is told that the start is bad: %t", does, bad)
		}
	}
	var unfit Unfit
	if _, err := try(t, "does not fit", "wait").run(context.Background()); !errors.As(err, &unfit) || unfit.Code != "tool_too_new" || err.Error() != "this needs version 9 ·[31mof the player API" {
		t.Errorf("a runner that does not fit: %v", err)
	}
	r := try(t, "plays", "wait")
	r.Runner = filepath.Join(r.home, "nothing")
	if _, err := r.run(context.Background()); err == nil || !strings.Contains(err.Error(), "the runner does not start") {
		t.Errorf("no runner at all: %v", err)
	}
	r = try(t, "plays", "wait")
	r.Python = filepath.Join(r.home, "nothing")
	if _, err := r.run(context.Background()); err == nil || !strings.Contains(err.Error(), "main.py does not start") {
		t.Errorf("no Python at all: %v", err)
	}
}

func TestARunnerThatDoesNotEnd(t *testing.T) {
	faster(t)
	r := try(t, "does not end", "wait")
	r.Start.Until = ptr(int64(5))
	began := time.Now()
	s, err := Run(context.Background(), r.Config)
	if err != nil || s.Ended != Finished || time.Since(began) > 5*time.Second {
		t.Errorf("after %v: %+v, %v", time.Since(began), s, err)
	}
	pid, err := os.ReadFile(filepath.Join(r.home, "runner-is-alive"))
	if err != nil || runs(string(pid)) {
		t.Errorf("the runner %s that does not end still runs, %v", pid, err)
	}
}

func TestACityThatDoesNotSayTheCash(t *testing.T) {
	r := try(t, "forgets the cash", "wait")
	r.Start.Until = ptr(int64(5))
	s, err := r.run(context.Background())
	if err != nil || s.Programs[0].Cash != nil || !strings.Contains(s.Text(), "–") {
		t.Errorf("%+v, %v\n%s", s, err, s.Text())
	}
}

// TestARunForADebugger waits for a program that the player starts, twice.
func TestARunForADebugger(t *testing.T) {
	r := try(t, "plays", "wait", "wait")
	r.Debug = true
	folder := filepath.Dir(r.Programs[0].File)
	file := filepath.Join(folder, ".delivery", "debug.env")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		defer stop()
		wait := func(text string, times int) bool {
			for range 500 {
				if strings.Count(r.out.String(), text) >= times {
					return true
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Errorf("the output never shows %q %d times:\n%s", text, times, r.out)
			return false
		}
		for n := range 2 {
			if !wait("DELIVERY_SOCKET=", 1) {
				return
			}
			values, err := os.ReadFile(file) // as an editor does
			if err != nil {
				t.Error(err)
				return
			}
			if names := regexp.MustCompile(`(?m)^[A-Z_]+`).FindAllString(string(values), -1); !slices.Equal(names, []string{"DELIVERY_SOCKET", "PYTHONPATH", "PYTHONHASHSEED", "PYTHONSAFEPATH"}) {
				t.Errorf("the file for the editor holds %v", names)
			}
			cmd := exec.Command(r.Python, "-m", "delivery", r.Programs[0].File)
			cmd.Env = append(slices.Clone(r.Env), strings.Split(strings.TrimSpace(string(values)), "\n")...)
			if err := cmd.Start(); err != nil {
				t.Error(err)
				return
			}
			ok := wait("it is here", n+1)
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if !ok || !wait("it has ended, and the city waits", n+1) {
				return
			}
		}
	}()
	s, err := r.run(ctx)
	if err != nil || s.Ended != Stopped {
		t.Errorf("%+v, %v", s, err)
	}
	r.shows("The city waits for main.py. Start it in your editor or your debugger:\n", "PYTHONPATH=/the/library\n", "PYTHONHASHSEED=0\n", "PYTHONSAFEPATH=1\n", "-m delivery main.py\n",
		"The values are in .delivery/debug.env there too")
	if left, err := os.ReadDir(folder); err != nil || slices.ContainsFunc(left, func(e os.DirEntry) bool { return e.Name() == ".delivery" }) {
		t.Errorf("the file for the editor is still there: %v, %v", left, err)
	}
}

// TestTheFileForADebugger: git does not see it, a second run takes it over, and what is somebody else's in that folder stays.
func TestTheFileForADebugger(t *testing.T) {
	folder, r := t.TempDir(), &run{}
	own := filepath.Join(folder, ".delivery")
	names := func() (all []string) {
		entries, _ := os.ReadDir(own)
		for _, e := range entries {
			all = append(all, e.Name())
		}
		return all
	}
	one, err := r.leave(folder, []string{"DELIVERY_SOCKET=one"})
	if err != nil || !slices.Equal(names(), []string{".gitignore", "debug.env"}) {
		t.Fatalf("%v, %v", names(), err)
	}
	if text, _ := os.ReadFile(filepath.Join(own, ".gitignore")); string(text) != "*\n" {
		t.Errorf("git is told %q", text)
	}
	if about, err := os.Stat(filepath.Join(own, "debug.env")); err != nil || runtime.GOOS != "windows" && about.Mode().Perm() != 0o600 {
		t.Errorf("others on this machine may read the file: %v, %v", about, err)
	}
	two, err := r.leave(folder, []string{"DELIVERY_SOCKET=two", "A=b c"})
	one()
	if text, _ := os.ReadFile(filepath.Join(own, "debug.env")); err != nil || string(text) != "DELIVERY_SOCKET=two\nA=b c\n" {
		t.Errorf("after the first run ended the file has %q, %v", text, err)
	}
	two()
	if names() != nil {
		t.Errorf("%v is left", names())
	}
	// What the player told git about that folder stays.
	if err := errors.Join(os.MkdirAll(own, 0o700), os.WriteFile(filepath.Join(own, ".gitignore"), []byte("debug.env\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if two, err = r.leave(folder, []string{"DELIVERY_SOCKET=mine"}); err != nil {
		t.Fatal(err)
	}
	two()
	if text, _ := os.ReadFile(filepath.Join(own, ".gitignore")); string(text) != "debug.env\n" {
		t.Errorf("the player's own .gitignore is now %q", text)
	}
	if err := os.RemoveAll(own); err != nil {
		t.Fatal(err)
	}
	two, err = r.leave(folder, []string{"DELIVERY_SOCKET=three"})
	if err := errors.Join(err, os.WriteFile(filepath.Join(own, "mine"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	two()
	if !slices.Equal(names(), []string{"mine"}) {
		t.Errorf("%v is left", names())
	}
	if _, err := r.leave(filepath.Join(own, "mine"), nil); err == nil {
		t.Error("a file cannot be written into a file")
	}
}
