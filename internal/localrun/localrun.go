// Package localrun runs a city on this machine: it starts the runner and the programs, shows what
// happens, and ends all of it in order. The runner has the rules of the game; nothing here has.
package localrun

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/output"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
	"github.com/oduvan/simgit-delivery-cli/internal/words"
)

// Program is one program of the run, with a company of its own.
type Program struct {
	File    string // its start file
	Name    string // what it is called in the run
	Company string
}

// Config is what a run needs.
type Config struct {
	Runner   string                  // the program to start
	Python   string                  // what runs the programs in Python. Without one it may be empty
	Go       string                  // what builds the programs in Go. The same
	Start    deliveryapi.RunnerStart // without the programs
	Programs []Program
	Env      []string
	In       io.Reader
	Out, Err io.Writer
	JSON     bool // every line of the runner as it is
	Quiet    bool // only the first line, what the programs print, and the summary
	Debug    bool // the player starts the first program
	Open     func(address string) error
}

// How a run can end.
const (
	Finished = "finished" // it reached its last tick
	Stopped  = "stopped"  // the player stopped it
	Crashed  = "crashed"  // a program ended
)

// Summary is what is left of a run.
type Summary struct {
	Type        string  `json:"type"` // summary
	Ended       string  `json:"ended"`
	Why         string  `json:"why"`
	From        string  `json:"started_from"`
	FromCity    string  `json:"from_city,omitempty"` // of a run that goes on from a real city
	FromTick    *int64  `json:"from_tick,omitempty"`
	Seed        string  `json:"seed"`
	Rules       int64   `json:"rules"`
	Commit      string  `json:"commit"`
	Tick        int64   `json:"tick"`
	Fingerprint string  `json:"fingerprint,omitempty"`
	Programs    []Count `json:"programs"`
}

// Count is one line of the summary.
type Count struct {
	Name     string `json:"name"`
	Company  string `json:"company_name"`
	Commands int    `json:"commands"`
	Refused  int    `json:"refused"`
	Errors   int    `json:"errors"` // mistakes in the program: in a handler, in a thread, or the one that ended it
	Cash     *int64 `json:"cash"`   // missing when the city could not say it any more
	Owed     *int64 `json:"owed"`   // what the company owes to the bank, missing in the same way
}

// Unfit is what a runner says that is too old or too new for this CLI.
type Unfit struct {
	error
	Code string
}

// BadStart is an error of what the runner was given, such as a setting that is not allowed.
type BadStart struct{ error }

// They are variables only for the tests.
var (
	starting = 30 * time.Second // how long the runner may take to have the city
	leaving  = 2 * time.Second  // how long a program may take to end by itself, and then after Ctrl-C
	closing  = 10 * time.Second // the same for the runner
	settling = time.Second      // how long the last word of a program that ended may take
	opening  = time.Second      // how long the browser may take before the run goes on without it
)

type run struct {
	Config
	out     *output.Checked // what the run itself writes. Out is the terminal of the first program
	summary Summary
	ready   deliveryapi.RunnerMessage
	made    []made // of each program in Go
	// For Go: a folder of this run, and which machine this is.
	temporary string
	machine   [2]string
	wide      int // of the longest name of a program
}

// ending is how a program ended.
type ending struct {
	program int
	err     error
}

// message is one line of the runner.
type message struct {
	deliveryapi.RunnerMessage
	line []byte
}

// Run runs the city until it reaches its last tick, ctx ends, or a program does.
func Run(ctx context.Context, cfg Config) (Summary, error) {
	r := &run{Config: cfg, out: output.Check(cfg.Out), summary: Summary{Type: "summary", From: "a new city"}}
	if from := cfg.Start.StartingPoint; from != nil {
		r.summary.FromCity, r.summary.FromTick = from.City, &from.Tick
	}
	for _, p := range cfg.Programs {
		r.Start.Programs = append(r.Start.Programs, deliveryapi.RunnerProgram{Name: p.Name, CompanyName: p.Company})
		r.summary.Programs = append(r.summary.Programs, Count{Name: p.Name, Company: p.Company})
		r.wide = max(r.wide, len([]rune(p.Name)))
	}

	city, err := r.startCity()
	if err != nil {
		return r.summary, err
	}
	defer city.end()
	if err := r.waitForCity(ctx, city); err != nil {
		return r.summary, err
	}
	tidy, err := r.build(ctx)
	defer tidy() // after the programs have ended
	if err != nil {
		return r.summary, err
	}
	r.greet()

	ended := make(chan ending, len(cfg.Programs))
	programs, err := r.startPrograms(ended)
	defer func() {
		city.end() // the programs see that the game is over, and end by themselves
		end(programs)
	}()
	if err != nil {
		return r.summary, err
	}
	if err := r.follow(ctx, city, programs, ended); err != nil {
		return r.summary, err
	}
	r.count()
	return r.summary, r.out.Err()
}

// ---------------------------------------------------------------- the runner

// city is the runner while it runs.
type city struct {
	cmd      *exec.Cmd
	input    io.WriteCloser // the runner ends when this does, also when this program is killed
	messages chan message   // closed when the runner said its last line
	over     chan struct{}
	ending   chan struct{} // closed when nobody reads the messages any more
}

func (r *run) startCity() (*city, error) {
	line, err := json.Marshal(r.Start)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(r.Runner)
	cmd.Env = Without(r.Env, "DELIVERY_KEY")
	cmd.Stderr = r.Err
	Apart(cmd) // Ctrl-C reaches every program of the terminal. The runner is ended after them
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("the runner does not start: %w", err)
	}
	c := &city{cmd: cmd, input: input, messages: make(chan message), over: make(chan struct{}), ending: make(chan struct{})}
	go func() {
		defer close(c.over)
		lines := bufio.NewReader(output)
		for {
			line, err := lines.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				m := message{line: bytes.TrimSpace(line)}
				// A line in a form this version does not know is passed on, and means nothing here.
				_ = json.Unmarshal(line, &m.RunnerMessage)
				select {
				case c.messages <- m:
				case <-c.ending:
				}
			}
			if err != nil {
				break
			}
		}
		close(c.messages)
		_ = cmd.Wait()
	}()
	if _, err := input.Write(append(line, '\n')); err != nil {
		c.end()
		return nil, fmt.Errorf("the runner does not take its start: %w", err)
	}
	return c, nil
}

// end ends the runner in order. It closes the sockets of the programs and removes its folder.
func (c *city) end() {
	select {
	case <-c.ending:
		return
	default:
		close(c.ending)
	}
	_ = c.input.Close()
	select {
	case <-c.over:
	case <-time.After(closing):
		_ = c.cmd.Process.Kill()
		<-c.over
	}
}

func (r *run) waitForCity(ctx context.Context, c *city) error {
	late := time.After(starting)
	for {
		select {
		case m, ok := <-c.messages:
			if !ok {
				return errors.New("the runner ended before it had a city")
			}
			if r.JSON {
				r.raw(m.line)
			}
			switch m.Type {
			case "error":
				err := errors.New(show.Clean(deref(m.Text)))
				c.end()
				if m.Code != nil {
					return Unfit{err, *m.Code}
				}
				if c.cmd.ProcessState.ExitCode() == 2 {
					return BadStart{err}
				}
				return err
			case "ready":
				if m.Address == nil || len(m.Programs) != len(r.Programs) {
					return errors.New("this runner says something else than this version of the CLI knows. A newer one may")
				}
				r.ready = m.RunnerMessage
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-late:
			return errors.New("the runner has no city after 30 seconds")
		}
	}
}

func (r *run) greet() {
	r.summary.Seed, r.summary.Commit = deref(r.ready.Seed), deref(r.ready.Commit)
	if from := deref(r.ready.StartedFrom); from != "" { // an older runner does not say it, and knows only a new city
		r.summary.From = show.Clean(from)
	}
	if r.ready.Rules != nil {
		r.summary.Rules = *r.ready.Rules
	}
	r.say("%s", "Local run · "+r.where())
	r.say("Look at it: %s", *r.ready.Address)
	if r.Open == nil {
		return
	}
	// On some systems the opener stays until the browser is closed.
	opened := make(chan error, 1)
	go func() { opened <- r.Open(*r.ready.Address) }()
	select {
	case err := <-opened:
		if err != nil {
			_, _ = fmt.Fprintf(r.Err, "delivery: the browser does not open: %s\n", show.Clean(err.Error()))
		}
	case <-time.After(opening):
	}
}

func (r *run) where() string {
	return fmt.Sprintf("%s · seed %s · rules version %d", r.summary.From, show.Clean(r.summary.Seed), r.summary.Rules)
}

// ---------------------------------------------------------------- the programs

type program struct {
	cmd   *exec.Cmd
	done  chan struct{}
	lines []*lines
}

func (r *run) startPrograms(ended chan<- ending) ([]*program, error) {
	var started []*program
	for i, p := range r.Programs {
		env := r.programEnv(p, r.ready.Programs[i].Socket)
		if i == 0 && r.Debug {
			r.explain(p, env)
			continue
		}
		cmd := exec.Command(r.Python, "-m", "delivery", filepath.Base(p.File))
		if p.InGo() {
			cmd = exec.Command(r.made[i].program)
		}
		cmd.Dir = filepath.Dir(p.File)
		cmd.Env = env
		cmd.WaitDelay = leaving
		one := &program{cmd: cmd, done: make(chan struct{})}
		if i == 0 {
			// The first program has the terminal, so a debugger in it can be typed to. What the
			// answers go to stays free of what a program prints.
			cmd.Stdin, cmd.Stdout, cmd.Stderr = r.In, r.Out, r.Err
			if r.JSON {
				cmd.Stdout = r.Err
			}
		} else {
			out, err := &lines{to: r.out, front: r.front(i)}, &lines{to: r.Err, front: r.front(i)}
			if r.JSON {
				out.to = r.Err
			}
			cmd.Stdout, cmd.Stderr, one.lines = out, err, []*lines{out, err}
		}
		if err := cmd.Start(); err != nil {
			return started, fmt.Errorf("%s does not start: %w", p.Name, err)
		}
		started = append(started, one)
		go func() {
			err := cmd.Wait()
			for _, l := range one.lines {
				l.flush()
			}
			close(one.done)
			ended <- ending{i, err}
		}()
	}
	return started, nil
}

// programEnv is the environment of a program: that of the terminal, with the way to the game and
// its library. The access key stays with the CLI.
func (r *run) programEnv(p Program, socket string) []string {
	env := Without(r.Env, "DELIVERY_KEY")
	env = append(env, "DELIVERY_SOCKET="+socket)
	if p.InGo() {
		return env // the library is a part of the program
	}
	if r.ready.Python != nil {
		path := *r.ready.Python
		if own := value(env, "PYTHONPATH"); own != "" {
			path += string(os.PathListSeparator) + own
		}
		env = append(env, "PYTHONPATH="+path)
	}
	// Python orders a set of texts by chance, a new one in every run. Two runs would then differ.
	// With the safe path, a file of the player's never takes the place of the library.
	for name, v := range map[string]string{"PYTHONHASHSEED": "0", "PYTHONUNBUFFERED": "1", "PYTHONSAFEPATH": "1"} {
		if value(env, name) == "" {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// explain says how the player starts the first program, in an editor or a debugger of any kind.
func (r *run) explain(p Program, env []string) {
	var to io.Writer = r.out
	if r.JSON {
		to = r.Err
	}
	folder, err := filepath.Abs(filepath.Dir(p.File))
	if err != nil {
		folder = filepath.Dir(p.File)
	}
	if p.InGo() {
		// The debugger builds the program itself, again after every change.
		flag := "-modfile=" + r.made[0].mod
		if strings.Contains(flag, " ") {
			flag = "'" + flag + "'"
		}
		_, _ = fmt.Fprintf(to, `The city waits for %s. Start it in your editor or your debugger:
  the folder        %s
  the build flags   %s -mod=readonly
  GOWORK=off
  DELIVERY_SOCKET=%s
`, p.Name, folder, flag, value(env, "DELIVERY_SOCKET"))
		return
	}
	_, _ = fmt.Fprintf(to, `The city waits for %s. Start it in your editor or your debugger:
  the folder    %s
  the module    %s -m delivery %s
  DELIVERY_SOCKET=%s
  PYTHONPATH=%s
  PYTHONHASHSEED=%s
  PYTHONSAFEPATH=%s
`, p.Name, folder, r.Python, filepath.Base(p.File), value(env, "DELIVERY_SOCKET"), value(env, "PYTHONPATH"), value(env, "PYTHONHASHSEED"), value(env, "PYTHONSAFEPATH"))
}

// end ends every program: they end by themselves when the runner is gone. One that waits in a
// debugger is told as with Ctrl-C, and one that does not listen is ended.
func end(programs []*program) {
	for _, step := range []func(*os.Process) error{nil, func(p *os.Process) error { return p.Signal(os.Interrupt) }, (*os.Process).Kill} {
		late := time.After(leaving)
		for _, p := range programs {
			if step != nil && !over(p) {
				_ = step(p.cmd.Process)
			}
		}
		for _, p := range programs {
			select {
			case <-p.done:
			case <-late:
				late = closed
			}
		}
	}
}

var closed = func() <-chan time.Time { c := make(chan time.Time); close(c); return c }()

func over(p *program) bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------- while it runs

func (r *run) follow(ctx context.Context, c *city, programs []*program, ended <-chan ending) error {
	left := map[string]<-chan time.Time{} // programs that closed their socket and still run
	crashed := ""                         // the company whose program ended, while its last word is on its way
	var settled <-chan time.Time
	for {
		var gone <-chan time.Time
		var who string
		if crashed == "" {
			for company, late := range left {
				who, gone = company, late
			}
		}
		select {
		case m, ok := <-c.messages:
			if !ok {
				return errors.New("the runner ended by itself. This is a mistake of the game, not of your program")
			}
			if m.Tick != nil {
				r.summary.Tick = *m.Tick
			}
			if r.JSON {
				r.raw(m.line)
			}
			switch m.Type {
			case "error":
				return errors.New(show.Clean(deref(m.Text)))
			case "finished":
				r.summary.Ended, r.summary.Fingerprint = Finished, deref(m.Fingerprint)
				r.summary.Why = "it reached its last tick"
				return nil
			case "program":
				i := r.index(m.Company)
				if i < 0 || m.Here == nil {
					break
				}
				if i == 0 && r.Debug {
					if *m.Here {
						r.tell(m, "it is here")
					} else {
						r.tell(m, "it has ended, and the city waits. Start it again the same way")
					}
				} else if !*m.Here && *m.Company == crashed {
					return nil
				} else if !*m.Here {
					left[*m.Company] = time.After(leaving)
				} else {
					delete(left, *m.Company)
				}
			default:
				r.happened(m)
			}
		case e := <-ended:
			if crashed != "" {
				break // the first one ended the run
			}
			r.crashed(e.program, how(e.err))
			if r.Programs[e.program].InGo() && e.err == nil {
				r.summary.Why += ": in Go, delivery.Run() has to be the last line of main"
			}
			if r.Programs[e.program].InGo() && status(e.err) == panicked {
				r.summary.Programs[e.program].Errors++ // nobody could tell the runner about it
			}
			if company := r.ready.Programs[e.program].Company; left[company] == nil && ctx.Err() == nil {
				// Its error comes over the runner, and may still be on its way. The runner says that
				// the program is gone when it has said all else.
				crashed, settled = company, time.After(settling)
				continue
			}
		case <-settled:
			return nil
		case <-gone:
			r.crashed(r.index(&who), "left the game and did not end")
		case <-ctx.Done():
		}
		if err := r.out.Err(); err != nil {
			return err // a full disk: what the run was for is lost, so it does not go on
		}
		if ctx.Err() != nil { // Ctrl-C reaches the programs too, and one may have ended first
			r.summary.Ended, r.summary.Why = Stopped, "you stopped it"
		}
		if r.summary.Ended != "" && crashed == "" || r.summary.Ended == Stopped {
			return nil
		}
	}
}

func (r *run) crashed(i int, how string) {
	r.summary.Ended = Crashed
	r.summary.Why = fmt.Sprintf("%s %s. A program of the game never ends by itself", r.Programs[i].Name, how)
}

func how(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code := exit.ExitCode(); code >= 0 {
			return fmt.Sprintf("ended with the status %d", code)
		}
		return "was ended: " + exit.String()
	}
	return "ended"
}

// panicked is the status that Go gives a program that it stopped.
const panicked = 2

func status(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 0
}

func (r *run) index(company *string) int {
	if company != nil {
		for i, p := range r.ready.Programs {
			if p.Company == *company {
				return i
			}
		}
	}
	return -1
}

// happened counts a message and prints it. A message this version does not know is passed over.
func (r *run) happened(m message) {
	switch {
	case m.Type == "event" && m.Event != nil:
		r.tell(m, words.Event(*m.Event))
	case m.Type == "command" && m.Name != nil:
		text := words.Command(*m.Name, m.Params)
		refused := m.Answer != nil && !m.Answer.Accepted
		if i := r.index(m.Company); i >= 0 {
			r.summary.Programs[i].Commands++
			if refused {
				r.summary.Programs[i].Refused++
			}
		}
		if refused {
			text += "   refused: " + words.Because(m.Answer.Code)
		}
		r.tell(m, text)
	case m.Type == "program_error":
		// The program printed it itself, so it is only counted.
		if i := r.index(m.Company); i >= 0 {
			r.summary.Programs[i].Errors++
		}
	case m.Type == "log" && m.Text != nil:
		for _, line := range strings.Split(show.Lines(*m.Text), "\n") {
			r.tell(m, "| "+line)
		}
	}
}

func (r *run) tell(m message, text string) {
	if r.JSON || r.Quiet && m.Type != "program" {
		return
	}
	_, _ = fmt.Fprintf(r.out, "tick %-6d%s%s\n", r.summary.Tick, r.front(r.index(m.Company)), text)
}

// front is the name of a program in front of what it does, when there are several.
func (r *run) front(i int) string {
	if len(r.Programs) < 2 || i < 0 {
		return ""
	}
	return r.Programs[i].Name + strings.Repeat(" ", r.wide-len([]rune(r.Programs[i].Name))) + "  "
}

func (r *run) say(format string, args ...any) {
	if !r.JSON {
		_, _ = fmt.Fprintf(r.out, format+"\n", args...)
	}
}

func (r *run) raw(line []byte) { _, _ = fmt.Fprintf(r.out, "%s\n", line) }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
