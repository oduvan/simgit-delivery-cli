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
		{Number: 4, Tick: 5, Until: 9, By: "ui", About: "work", Car: ptr("1"), Result: "lost", Money: -1482, Steps: []deliveryapi.DecisionStep{}},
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
