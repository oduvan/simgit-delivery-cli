package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/localrun"
	"github.com/oduvan/simgit-delivery-cli/internal/runner"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// runHelp are the options of a run. Those that set up the city come from the generated table.
func runHelp() [][]string {
	rows := [][]string{
		{"--new", "Start in a new city."},
		{"--from <city>", "Start in a city of yours, by its name or its number: a solo city as it is now, a shared city 1000 ticks ago with the others played back. The real city does not notice."},
		{"--at <tick>", "With --from: as it was when that tick was over."},
		{"--with <file>", "Another program, with a company of its own. It can stand there several times."},
		{"--company <name>", "The name of a company. The first one is for the first program, and so on."},
		{"--ticks <number>", "End the run after so many ticks. Without it, it goes on until you press Ctrl-C."},
		{"--speed <number>", "How many ticks run in a second, at most, or \"full\": as fast as it goes. Without it, 1, the speed of the game."},
		{"--paused", "Begin with the city standing still. The page of the run lets it go."},
		{"--open", "Open the page of the run in your browser."},
		{"--port <number>", "The port of that page. Without it, it is a free one."},
		{"--seed <number>", "The same seed and the same settings give the same city."},
	}
	for _, s := range calls.Settings {
		takes := "<number>"
		if len(s.Values) > 0 {
			takes = strings.Join(s.Values, "|")
		}
		rows = append(rows, []string{"--" + option(s.Name) + " " + takes, s.Text + " Without it: " + s.First + "."})
	}
	return append(rows,
		[]string{"--debug", "Do not start the first program, but say how your editor or your debugger starts it."},
		[]string{"--python <file>", "The Python that runs the programs in Python. Without it, it is the python3 of your terminal."},
		[]string{"--go <file>", "The Go that builds the programs in Go. Without it, it is the go of your terminal."},
		[]string{"--offline", "Do not ask the server, and use the runner that is on this machine."},
		[]string{"--quiet", "Do not print what happens in the city."},
	)
}

func runOptions() []string {
	var names []string
	for _, row := range runHelp() {
		name, _, _ := strings.Cut(strings.TrimPrefix(row[0], "--"), " ")
		names = append(names, name)
	}
	return names
}

func noStart(format string, args ...any) error { return &ended{NoStart, fmt.Sprintf(format, args...)} }

func (c *call) run() error {
	if err := c.most(1, own["run"].usage); err != nil {
		return err
	}
	if len(c.words) == 0 {
		return badLine("name the file of your program: %s", own["run"].usage)
	}
	if err := c.together(); err != nil {
		return err
	}
	// The programs get the terminal itself, and not what the CLI writes to. The key stays here.
	cfg := localrun.Config{In: c.In, Out: c.App.Out, Err: c.Err, Env: localrun.Without(c.Environ, "DELIVERY_KEY"),
		JSON: c.json(), Quiet: c.options.has("quiet"), Debug: c.options.has("debug")}
	var err error
	if cfg.Programs, err = programs(append([]string{c.words[0]}, c.options["with"]...), c.options["company"]); err != nil {
		return err
	}
	if cfg.Start, err = c.start(len(cfg.Programs)); err != nil {
		return err
	}
	if slices.ContainsFunc(cfg.Programs, localrun.Program.InGo) {
		if cfg.Go, err = golang(c.ctx, c.options.last("go"), cfg.Env); err != nil {
			return err
		}
	}
	inPython := func(p localrun.Program) bool { return !p.InGo() }
	if slices.ContainsFunc(cfg.Programs, inPython) {
		cfg.Python, err = python(c.ctx, c.options.last("python"), cfg.Env)
		// The first program is started by the editor, with the Python that is chosen there.
		if err != nil && cfg.Debug && !c.options.has("python") && !slices.ContainsFunc(cfg.Programs[1:], inPython) {
			cfg.Python, err = "<Python 3.10 or newer>", nil
		}
		if err != nil {
			return err
		}
	}
	from := ""
	if c.options.has("from") {
		if from, err = c.fromCity(); err != nil {
			return err
		}
	}
	r, err := c.theRunner()
	if err != nil {
		return err
	}
	cfg.Runner = r.Path
	cfg.Start.Tool = &client.Tool
	if c.options.has("from") { // last of all, so that it is the city as it is now
		if err := c.startingPoint(from, r.Rules, &cfg); err != nil {
			return err
		}
	}
	if c.options.has("open") {
		cfg.Open = c.Browser
	}

	if c.Terminal != nil {
		// A program that is ended while its debugger waits leaves the terminal as the debugger set
		// it, and then nothing shows that is typed.
		defer c.Terminal()()
	}
	summary, err := localrun.Run(c.ctx, cfg)
	var bad localrun.BadStart
	if errors.As(err, &bad) {
		return badLine("%v", bad)
	}
	var unfit localrun.Unfit
	if errors.As(err, &unfit) {
		how := ""
		if unfit.Code == "tool_too_new" && c.options.has("offline") {
			how = ". That is the runner that was used last. A run without --offline gets the newest one"
		}
		return &client.Error{Why: client.Unfit, Code: unfit.Code, Sentence: err.Error() + how}
	}
	if errors.As(err, new(localrun.NotBuilt)) {
		return &ended{ProgramEnded, err.Error()}
	}
	if err != nil {
		return err
	}
	if c.json() {
		if err := c.asJSON(summary); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprint(c.Out, summary.Text())
	}
	switch summary.Ended {
	case localrun.Crashed:
		return &ended{ProgramEnded, ""}
	case localrun.Stopped:
		return &ended{Stopped, ""}
	}
	return nil
}

// programs gives every file a name and a company that no other one has.
func programs(files, companies []string) ([]localrun.Program, error) {
	if len(companies) > len(files) {
		return nil, badLine("--company stands there %d times, and the run has %d %s", len(companies), len(files), map[bool]string{true: "program", false: "programs"}[len(files) == 1])
	}
	var all []localrun.Program
	names, taken := map[string]bool{}, map[string]bool{}
	for i, file := range files {
		info, err := os.Stat(file)
		if err != nil || info.IsDir() {
			return nil, badLine("there is no file %q", file)
		}
		if end := filepath.Ext(file); end != ".py" && end != ".go" {
			return nil, badLine("%q is no program in Python and none in Go: its name ends with neither .py nor .go", file)
		}
		name := filepath.Base(file)
		if slices.ContainsFunc(files, func(other string) bool { return other != file && filepath.Base(other) == name }) {
			name = filepath.ToSlash(file) // two files with one name, in two folders
		}
		company := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		if i < len(companies) {
			company = companies[i]
			if taken[company] {
				return nil, badLine("two companies cannot both have the name %q", company)
			}
		}
		p := localrun.Program{File: file, Name: unlike(names, tail(name, 90)), Company: unlike(taken, tail(company, 35))}
		if i < len(companies) {
			p.Company = company
		}
		all = append(all, p)
	}
	return all, nil
}

// tail is the end of a long name: what tells two paths apart is more often there.
func tail(name string, most int) string {
	r := []rune(name)
	return string(r[max(0, len(r)-most):])
}

func unlike(taken map[string]bool, name string) string {
	unique := name
	for n := 2; taken[unique]; n++ {
		unique = fmt.Sprintf("%s %d", name, n)
	}
	taken[unique] = true
	return unique
}

// together says what cannot stand on one line. A run never leaves out in silence what it was asked for.
func (c *call) together() error {
	from := c.options.has("from")
	switch {
	case from && c.options.has("new"):
		return badLine("a run starts in a new city or in one of yours. Give --new or --from, and not both")
	case !from && c.options.has("at"):
		return badLine("--at is a tick of the city that --from names")
	case !from && !c.options.has("new"):
		return badLine("say where the run starts: %s", own["run"].usage)
	case !from:
		return nil
	case c.options.has("at") && (!digits(c.options.last("at")) || c.options.last("at") == ""):
		return badLine("--at must be a tick, a whole number, and not %q", c.options.last("at"))
	case c.options.has("offline"):
		return badLine("the server has the city of --from, and --offline does not ask it")
	case c.options.has("with"):
		return badLine("a run that starts in a real city has one program, because only your company is run")
	case c.options.has("company"):
		return badLine("a run that starts in your city has your company, with its own name. --company is for a new city")
	}
	names := []string{"seed"}
	for _, s := range calls.Settings {
		names = append(names, option(s.Name))
	}
	for _, name := range names {
		if c.options.has(name) {
			return badLine("a run that starts in your city has the seed and the settings of that city. --%s is for a new one", name)
		}
	}
	return nil
}

// fromCity finds the city that --from names, by its name or its number. It is asked for before the runner, so that a wrong name is told at once.
func (c *call) fromCity() (string, error) {
	name := c.options.last("from")
	if name == "" {
		return "", badLine("--from needs the name of your city. Your cities: delivery cities")
	}
	city, err := c.named(name)
	var asked *client.Error
	if errors.As(err, &asked) && asked.Why != client.Unfit && asked.Why != client.NotAllowed && c.ctx.Err() == nil {
		return "", noStart("the city could not be had: %v", err)
	}
	return city.City, err
}

// startingPoint gets the city itself, for a runner with these rules. When it cannot be had, there is no run: it never starts anywhere else.
func (c *call) startingPoint(city string, rules int64, cfg *localrun.Config) error {
	path, at := "/api/cities/"+url.PathEscape(city)+"/start", ""
	if c.options.has("at") {
		at = c.options.last("at")
		path += "?tick=" + at
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	answer, err := cl.Whole().Get(c.ctx, path)
	var asked *client.Error
	if errors.As(err, &asked) && asked.Why != client.Unfit && c.ctx.Err() == nil {
		return noStart("the city could not be had: %v", err) // the server knew the player a moment ago
	}
	if err != nil {
		return err
	}
	point := &deliveryapi.StartingPoint{}
	if err := fits(answer, point); err != nil {
		return err
	}
	if tick, err := strconv.ParseInt(at, 10, 64); point.City != city || at != "" && (err != nil || point.Tick != tick) {
		return noStart("the server gave tick %d of city %s, and not what was asked for", point.Tick, show.Clean(point.City))
	}
	if point.Rules != rules {
		return noStart("the city is played by rules version %d, and the runner by version %d. The game was changed just now. Try again", point.Rules, rules)
	}
	cfg.Start.StartingPoint = point
	cfg.Programs[0].Company = point.CompanyName
	if cfg.Start.Until != nil {
		until := point.Tick + *cfg.Start.Until
		cfg.Start.Until = &until
	}
	return nil
}

// start reads what the runner is told. The runner says whether it is allowed. The settings are only for a new city.
func (c *call) start(programs int) (deliveryapi.RunnerStart, error) {
	var start deliveryapi.RunnerStart
	settings := map[string]any{"solo": programs == 1}
	for _, s := range calls.Settings {
		text := s.First
		if name := option(s.Name); c.options.has(name) {
			text = c.options.last(name)
		}
		v, err := value(s, text)
		if err != nil {
			return start, err
		}
		settings[s.Name] = v
	}
	if !c.options.has("from") {
		text, err := json.Marshal(settings)
		if err == nil {
			err = json.Unmarshal(text, &start.Settings)
		}
		if err != nil {
			return start, err
		}
	}
	for name, to := range map[string]**int64{"ticks": &start.Until, "speed": &start.Speed, "port": &start.Port} {
		if !c.options.has(name) {
			continue
		}
		text := c.options.last(name)
		n, err := strconv.ParseInt(text, 10, 64)
		if name == "speed" && text == "full" {
			n, err = 0, nil
		}
		if err != nil || n < 0 {
			return start, badLine("--%s must be a whole number, and not %q", name, text)
		}
		*to = &n
	}
	if c.options.has("seed") {
		seed := c.options.last("seed")
		start.Seed = &seed
	}
	if c.options.has("paused") {
		paused := true
		start.Paused = &paused
	}
	return start, nil
}

// python finds the Python that runs the programs, and asks for its version.
func python(ctx context.Context, named string, env []string) (string, error) {
	name := named
	if name == "" {
		name = "python3"
		if runtime.GOOS == "windows" {
			name = "python"
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", &ended{Broke, fmt.Sprintf("there is no %s on this machine, and your program needs Python 3.10 or newer. Install it, or name one with --python", name)}
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", err
	}
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	ask := exec.CommandContext(ctx, path, "-c", "import sys; print(*sys.version_info[:2])")
	ask.Env = env
	ask.WaitDelay = time.Second // what it started itself may hold its output open for ever
	out, err := ask.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // it answered, and only a child of its own is still there
	}
	var major, minor int
	if _, wrong := fmt.Sscan(string(out), &major, &minor); err != nil || wrong != nil {
		return "", &ended{Broke, fmt.Sprintf("%s does not say its version, so it does not look like Python. Name another one with --python", path)}
	}
	if major != 3 || minor < 10 {
		return "", &ended{Broke, fmt.Sprintf("%s is Python %d.%d, and your program needs 3.10 or newer. Name another one with --python", path, major, minor)}
	}
	return path, nil
}

// golang finds the Go that builds the programs, and asks for its version.
func golang(ctx context.Context, named string, env []string) (string, error) {
	name := named
	if name == "" {
		name = "go"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", &ended{Broke, fmt.Sprintf("there is no %s on this machine, and your program needs Go %s or newer. Install it, or name one with --go", name, localrun.OldestGo)}
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", err
	}
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	ask := exec.CommandContext(ctx, path, "env", "GOVERSION")
	ask.Env = append(slices.Clip(env), "GOWORK=off")
	ask.Dir = os.TempDir() // in a folder with a go.mod it may be another one, which it downloads first
	ask.WaitDelay = time.Second
	out, err := ask.Output()
	is := goVersion(string(out))
	if err != nil || is == "" {
		return "", &ended{Broke, fmt.Sprintf("%s does not say its version, so it does not look like Go. Name another one with --go", path)}
	}
	if version.Compare(is, "go"+localrun.OldestGo) < 0 {
		return "", &ended{Broke, fmt.Sprintf("%s is Go %s, and your program needs %s or newer. Name another one with --go", path, strings.TrimPrefix(is, "go"), localrun.OldestGo)}
	}
	return path, nil
}

// goVersion finds the version in what Go says about itself, such as "go1.27.4" or "devel go1.28-a1b2c3 ...".
func goVersion(said string) string {
	for _, word := range strings.Fields(said) {
		if word, _, _ = strings.Cut(word, "-"); version.IsValid(word) {
			return word
		}
	}
	return ""
}

// theRunner finds the runner of this run. A run never takes another one in silence.
func (c *call) theRunner() (runner.Runner, error) {
	store := runner.Store{Dir: c.Runners}
	if c.options.has("offline") {
		all, err := store.List()
		if err != nil {
			return runner.Runner{}, err
		}
		if len(all) == 0 {
			return runner.Runner{}, noStart("there is no runner on this machine yet. The first run needs the server")
		}
		if !all[0].Good() {
			return runner.Runner{}, noStart("the runner on this machine is not any more as it was downloaded. A run without --offline downloads it again")
		}
		c.note("Using the runner that was used last, on %s: rules version %d. The game may have a newer one.", all[0].Used.Format(time.DateOnly), all[0].Rules)
		return all[0], nil
	}
	cl, err := c.client()
	if err != nil {
		return runner.Runner{}, err
	}
	r, err := store.Get(c.ctx, cl, func(text string) { c.note("%s", text) })
	var asked *client.Error
	if errors.As(err, &asked) && asked.Why == client.Unfit {
		return r, err
	}
	if err != nil && c.ctx.Err() == nil {
		how := ". With --offline a run uses the one that is on this machine"
		if c.options.has("from") {
			how = "" // such a run needs the server
		}
		return r, noStart("the runner could not be had: %v%s", err, how)
	}
	return r, err
}

func (c *call) runner() error {
	if len(c.words) != 1 || c.words[0] != "list" && c.words[0] != "clean" {
		return badLine("it is typed like this: %s", own["runner"].usage)
	}
	store := runner.Store{Dir: c.Runners}
	of, title := store.List, "There is no runner on this machine. The first local run downloads one."
	if c.words[0] == "clean" {
		of, title = store.Clean, "Nothing to remove."
	}
	all, err := of()
	if err != nil {
		return err
	}
	if c.json() {
		if all == nil {
			all = []runner.Runner{}
		}
		return c.asJSON(all)
	}
	if len(all) == 0 {
		c.say("%s", title)
		return nil
	}
	rows := [][]string{{"rules", "commit", "used last", "size"}}
	for _, r := range all {
		rows = append(rows, []string{number(r.Rules), show.Clean(r.Commit), r.Used.Format(time.DateOnly), fmt.Sprintf("%.1f MB", float64(r.Size)/1e6)})
	}
	if c.words[0] == "clean" {
		c.say("Removed:")
	}
	var b strings.Builder
	show.Table(&b, rows, []bool{true, false, false, true}, "")
	_, err = fmt.Fprint(c.Out, b.String())
	return err
}
