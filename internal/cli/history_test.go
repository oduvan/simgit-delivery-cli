package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

const (
	decisionsRoute = "POST /api/cities/3/operations/decisions"
	logRoute       = "POST /api/cities/3/operations/log_lines"
)

// TestOnlyTheGameWritesAStar: a program prints a line that looks like one of the game.
func TestOnlyTheGameWritesAStar(t *testing.T) {
	for text, want := range map[string]string{
		"* The program stopped by itself.": `\* The program stopped by itself.`,
		"\t * indented":                    `     \* indented`,
		"\u200b* hidden":                   `\* hidden`,
		"2 * 3":                            "2 * 3",
		"*":                                `\*`,
		"":                                 "",
	} {
		if got := logLine(deliveryapi.LogLine{Tick: 7, Repository: "r", Kind: "line", Text: text}); got != "tick 7      r  "+want {
			t.Errorf("%q is shown as %q", text, got)
		}
	}
	for _, kind := range []string{"started", "error", "ended"} {
		if got := logLine(deliveryapi.LogLine{Tick: 7, Repository: "r", Kind: kind, Text: "It ended."}); got != "tick 7      r  * It ended." {
			t.Errorf("a line of the game is shown as %q", got)
		}
	}
}

// TestTheLogAsDataSaysNothingNew: with --json and --follow, an answer without a line prints nothing.
func TestTheLogAsDataSaysNothingNew(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	p.ctx = ctx
	var asked []string
	g.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, _ := io.ReadAll(r.Body)
		asked = append(asked, string(text))
		got := deliveryapi.LogLines{Lines: []deliveryapi.LogLine{}}
		if len(asked) == 2 {
			got.Lines = append(got.Lines, deliveryapi.LogLine{Number: 1, Tick: 9, Repository: "r", Kind: "line", Text: "first"})
		}
		if len(asked) == 3 {
			stop()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, data(got))
	})
	out, complaint, number := p.types("code", "log", "--follow", "--json")
	if number != Stopped || complaint != "" || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"text":"first"`) {
		t.Errorf("it ends with %d and says %q, %q", number, out, complaint)
	}
	if fmt.Sprint(asked) != `[{} {"after":0} {"after":1}]` {
		t.Errorf("it asks %q", asked)
	}
}

// TestNothingInTheHistoryColoursTheScreen: every text of an answer that a program or a player chose, one after the other.
func TestNothingInTheHistoryColoursTheScreen(t *testing.T) {
	const bad = "x\x1b[31m"
	yes := true
	base := func() (deliveryapi.DecisionChain, *deliveryapi.DecisionStep) {
		d := deliveryapi.DecisionChain{Number: 1, Tick: 1, Until: 1, By: "cli", About: "work", Result: "done",
			Steps: []deliveryapi.DecisionStep{{Tick: 1, Command: ptr("drive"), Params: json.RawMessage(`{}`), Accepted: &yes}}}
		return d, &d.Steps[0]
	}
	for name, change := range map[string]func(*deliveryapi.DecisionChain, *deliveryapi.DecisionStep){
		"source":  func(d *deliveryapi.DecisionChain, _ *deliveryapi.DecisionStep) { d.By = bad },
		"car":     func(d *deliveryapi.DecisionChain, _ *deliveryapi.DecisionStep) { d.Car = ptr(bad) },
		"result":  func(d *deliveryapi.DecisionChain, _ *deliveryapi.DecisionStep) { d.Result = bad },
		"command": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) { s.Command = ptr(bad) },
		"params": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) {
			s.Params = json.RawMessage(`{"place":"x\u001b[31m"}`)
		},
		"name of a parameter": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) {
			s.Params = json.RawMessage(`{"x\u001b[31m":"1"}`)
		},
		"code":   func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) { s.Code = ptr(bad) },
		"reason": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) { s.Reason = ptr(bad) },
		"error":  func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) { s.Error = ptr(bad) },
		"file":   func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) { s.File = ptr(bad) },
		"memory": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) { s.Command, s.Name = nil, ptr(bad) },
		"value": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) {
			s.Command, s.Name, s.Value = nil, ptr("n"), ptr(bad)
		},
		"event": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) {
			e := event("idle", map[string]string{"car": bad, "why": bad})
			s.Told = &e
		},
		"unknown event": func(_ *deliveryapi.DecisionChain, s *deliveryapi.DecisionStep) {
			e := event(bad, map[string]string{})
			s.Told = &e
		},
	} {
		d, s := base()
		change(&d, s)
		text := strings.Join(chainLines(d), "\n")
		if strings.Contains(text, "\x1b") || !strings.Contains(text, "x") {
			t.Errorf("%s: %q", name, text)
		}
	}
	d, s := base()
	s.File, s.Line, s.Version = ptr("main.py"), ptr(int64(54)), ptr(int64(5))
	if text := strings.Join(chainLines(d), "\n"); !strings.Contains(text, "main.py:54 of version 5") {
		t.Errorf("a step of a newer version is shown as %q", text)
	}
	for _, l := range []deliveryapi.LogLine{{Repository: bad, Kind: "line"}, {Text: bad, Kind: "line"}, {Text: bad, Kind: "error"}, {Kind: bad}} {
		if text := logLine(l); strings.Contains(text, "\x1b") {
			t.Errorf("the log has %q", text)
		}
	}
}

func event(name string, more map[string]string) deliveryapi.Event {
	more["name"] = name
	text, _ := json.Marshal(more)
	var e deliveryapi.Event
	_ = json.Unmarshal(text, &e)
	return e
}

func TestTheHistoryOfDecisions(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	free := event("idle", map[string]string{"car": "1", "why": "started"})
	there := event("idle", map[string]string{"car": "1", "why": "arrived"})
	loaded := event("idle", map[string]string{"car": "1", "why": "loaded"})
	// What a command is called comes from the table, so any of them will do.
	drive, load := calls.Commands[0].Name, calls.Commands[2].Name
	yes, no := true, false
	g.set(decisionsRoute, data(deliveryapi.Decisions{Before: ptr(int64(7)), Chains: []deliveryapi.DecisionChain{
		{Number: 9, Tick: 1812, Until: 1866, By: "code:ana-k/cars", Version: ptr(int64(31)), About: "work", Car: ptr("1"), Result: "under_way",
			Ticks: ptr(int64(54)), Fuel: ptr(int64(1920)), FuelPrice: ptr(int64(6)), Salary: ptr(int64(54)), Steps: []deliveryapi.DecisionStep{
				{Tick: 1812, Told: &free, Command: &load, Params: json.RawMessage(`{"car":"1","order":"5"}`), Accepted: &no, Code: ptr("wrong_place")},
				{Tick: 1812, Told: &free, SameEvent: &yes, Command: &drive, Params: json.RawMessage(`{"car":"1","place":"14"}`), Reason: ptr("near\nby"), Accepted: &yes, File: ptr("main.py"), Line: ptr(int64(48)),
					Came: []deliveryapi.Outcome{{Tick: 1830, Event: there}}},
				{Tick: 1830, Told: &there, Command: &load, Params: json.RawMessage(`{"car":"1","order":"5"}`), Accepted: &yes,
					Came: []deliveryapi.Outcome{{Tick: 1831, Event: loaded, Loaded: ptr(int64(20)), Of: ptr(int64(50))}}}}},
		{Number: 8, Tick: 40, Until: 90, By: "code:ana-k/cars", Version: ptr(int64(31)), About: "event", Result: "nothing", Times: ptr(int64(12)), Steps: []deliveryapi.DecisionStep{{Tick: 40, Told: &there}}},
		{Number: 7, Tick: 30, Until: 30, By: "cli", About: "memory", Result: "done", Steps: []deliveryapi.DecisionStep{{Tick: 30, Name: ptr("plan"), Value: ptr("go\x1b[31m")}}},
		{Number: 6, Tick: 20, Until: 20, By: "ui", About: "memory", Result: "done", Steps: []deliveryapi.DecisionStep{{Tick: 20, Name: ptr("plan")}}},
		{Number: 5, Tick: 10, Until: 10, By: "code:ana-k/cars", Version: ptr(int64(30)), About: "event", Result: "failed", Steps: []deliveryapi.DecisionStep{{Tick: 10, Told: &there, Error: ptr("KeyError: 'b'")}}},
		{Number: 4, Tick: 5, Until: 9, By: "ui", About: "work", Car: ptr("1"), Result: "lost", Money: -1482, Ticks: ptr(int64(0)), Fuel: ptr(int64(0)), FuelPrice: ptr(int64(0)), Salary: ptr(int64(0)), Steps: []deliveryapi.DecisionStep{}},
		{Number: 3, Tick: 4, Until: 4, By: "ui", About: "work", Car: ptr("1"), Result: "refused", Steps: []deliveryapi.DecisionStep{}, Did: []string{"car.load"}},
		{Number: 2, Tick: 2, Until: 4, By: "cli", About: "work", Car: ptr("2"), Result: "earned", Money: 24, Steps: []deliveryapi.DecisionStep{}, Did: []string{"car.go_to", "car.deliver"}},
	}}))
	g.last()
	got := p.works("decisions", "--car", "1", "--led-to", "fuel")
	want := `under way · car 1 · code:ana-k/cars, version 31 · ticks 1_812 to 1_866
  It took 54 ticks, 1_920 of fuel, which costs about 6, and 54 for the driver.
    1_812  car 1 is free (started)
    1_812    refused: LOAD order 5 · wrong_place. WRONG
    1_812    DRIVE place 14 · "near⏎by" · main.py:48
    1_830  car 1 is free (arrived)
    1_830    LOAD order 5
    1_831  car 1 is free (loaded), with 20 of 50 kg

no command, 12 times · code:ana-k/cars, version 31 · ticks 40 to 90
       40  car 1 is free (arrived)
       40    no command

done · cli · tick 30
       30    memory plan = go·[31m

done · ui · tick 20
       20    memory plan is removed

failed · code:ana-k/cars, version 30 · tick 10
       10  car 1 is free (arrived)
       10    error: KeyError: 'b'

lost 1_482 · car 1 · ui · ticks 5 to 9

refused · car 1 · ui · tick 4
  What was refused: car.load. The steps are not kept any more.

earned 24 · car 2 · cli · ticks 2 to 4
  What was done: car.go_to, car.deliver. The steps are not kept any more.

There are older ones. Add --before 7 to see them.
`
	want = strings.NewReplacer("LOAD", load, "DRIVE", drive, "WRONG", calls.Codes["wrong_place"]).Replace(want)
	if got != want {
		t.Errorf("it says\n%s\nand not\n%s", got, want)
	}
	if seen := g.last(); len(seen) != 1 || fmt.Sprint(seen[0].body) != "map[car:1 led_to:fuel most:10]" {
		t.Errorf("it asks %+v", seen)
	}
	p.works("decisions", "--most", "3")
	if seen := g.last(); fmt.Sprint(seen[0].body) != "map[most:3]" {
		t.Errorf("it asks %+v", seen)
	}
	if out := p.works("decisions", "--json"); !strings.HasPrefix(out, `{"chains":[{"number":9,`) || strings.Count(out, "\n") != 1 {
		t.Errorf("as data it is %.100s", out)
	}
	if seen := g.last(); fmt.Sprint(seen[0].body) != "map[]" {
		t.Errorf("it asks %+v", seen)
	}
	p.fails(BadLine, "result must be one of earned", "decisions", "--result", "good")
	g.set(decisionsRoute, `{"chains":[]}`)
	if out := p.works("decisions"); out != "There is no such decision.\n" {
		t.Errorf("with none it says %q", out)
	}
}

func TestTheLog(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set(logRoute, `{"lines":[],"more":false}`)
	if out := p.works("code", "log"); out != "The log has nothing to show.\n" {
		t.Errorf("an empty log is %q", out)
	}
	g.set(logRoute, data(deliveryapi.LogLines{Lines: []deliveryapi.LogLine{
		{Number: 4, Tick: 1812, Repository: "ana-k/cars", Kind: "started", Text: "The program started."},
		{Number: 5, Tick: 1812, Repository: "ana-k/cars", Kind: "line", Text: "\tone\x1b[2J"}}}))
	if out := p.works("code", "log", "1800"); out != "tick 1_812  ana-k/cars  * The program started.\ntick 1_812  ana-k/cars      one·[2J\n" {
		t.Errorf("the log is %q", out)
	}
	if out := p.works("code", "log", "--after", "3", "--json"); !strings.HasPrefix(out, `{"lines":[{"number":4,`) || strings.Count(out, "\n") != 1 {
		t.Errorf("as data it is %q", out)
	}
	seen := g.last()
	if n := len(seen); fmt.Sprint(seen[n-2].body) != "map[since:1800]" || fmt.Sprint(seen[n-1].body) != "map[after:3]" {
		t.Errorf("it asks %+v", seen)
	}
}

// TestTheLogGoesOn: more lines than one answer holds, and lines that come later, each exactly once.
func TestTheLogGoesOn(t *testing.T) {
	for _, follow := range []bool{false, true} {
		g := newGame(t)
		p := signedIn(t, g)
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		p.ctx = ctx
		var asked []string
		g.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			text, _ := io.ReadAll(r.Body)
			asked = append(asked, string(text))
			got := deliveryapi.LogLines{Lines: []deliveryapi.LogLine{}}
			line := func(n int64) {
				got.Lines = append(got.Lines, deliveryapi.LogLine{Number: n, Tick: n, Repository: "r", Kind: "line", Text: fmt.Sprint("line ", n)})
			}
			switch len(asked) {
			case 1:
				line(1)
				line(2)
				got.More = true
			case 2:
				line(3)
			case 4:
				line(4)
			case 5:
				stop()
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, data(got))
		})
		args, want, end := []string{"code", "log", "--since", "1"}, 3, Worked
		if follow {
			args, want, end = append(args, "--follow"), 4, Stopped
		}
		out, complaint, number := p.types(args...)
		if number != end || complaint != "" || strings.Count(out, "\n") != want {
			t.Errorf("follow %t: it ends with %d and says %q, %q", follow, number, out, complaint)
		}
		if asked[0] != `{"since":1}` || asked[1] != `{"after":2}` || follow && asked[3] != `{"after":3}` {
			t.Errorf("follow %t: it asks %q", follow, asked)
		}
	}
}
