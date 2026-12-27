package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

// fullDisk takes nothing.
type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left") }

func TestAnAnswerThatCannotBeWrittenIsNoSuccess(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	p.to = fullDisk{}
	for _, line := range [][]string{{"show", "me", "--json"}, {"show", "me"}, {"status"}, {"status", "--json"}, {"cities"}, {"changes"}, {"changes", "--json"},
		command(), {"memory", "set", "a", "b"}, {"memory", "get", "a"}, {"use", "3"}, {"version"}, {"help"}, {"help", "--json"}, {"runner", "list"}, {"logout"}} {
		p.fails(Broke, "the output could not be written: no space left", line...)
	}
	// What the game said about a command is more than that.
	g.set("POST /api/cities/3/commands", `{"accepted":false,"code":"no_route"}`)
	p = signedIn(t, g)
	p.to = fullDisk{}
	if _, _, number := p.types(command()...); number != Refused {
		t.Errorf("a refused command ends with %d", number)
	}

	h := newAtHome(t, "plays")
	h.to = fullDisk{}
	for _, more := range []string{"--json", "--quiet"} {
		if _, note, number := h.types("run", h.has("main.py", "wait"), "--new", "--ticks", "5", "--python", h.self, more); number != Broke || !strings.Contains(note, "no space left") {
			t.Errorf("a run with %s ends with %d: %s", more, number, note)
		}
	}
}

// TestAnAnswerInAnotherFormIsNoAnswer: whatever the status says, it is never taken for what was asked.
func TestAnAnswerInAnotherFormIsNoAnswer(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	lines := map[string][][]string{
		"GET /api/cities":                                 {{"cities"}, {"use", "3"}},
		"GET /api/cities/3":                               {{"status"}},
		"GET /api/cities/3/data/me":                       {{"show", "me"}, {"status"}},
		"GET /api/cities/3/data/city":                     {{"show", "city"}, {"changes"}},
		"GET /api/cities/3/data/memory":                   {{"memory", "list"}},
		"GET /api/cities/3/changes":                       {{"changes", "--since", "1"}},
		"POST /api/cities/3/commands":                     {command()},
		"POST /api/cities/3/operations/can":               {append([]string{"can"}, command()...)},
		"POST /api/cities/3/operations/city.route_length": {{"city", "route-length", "1", "2"}},
		"POST /api/cities/3/operations/memory_write":      {{"memory", "set", "a", "b"}},
		"GET /api/key":                                    {{"login"}},
	}
	p.in = goodKey
	for route, all := range lines {
		g.mu.Lock()
		right, had := g.answers[route]
		g.mu.Unlock()
		wrong := []string{`{"error":"the city is broken"}`, "null", "null\n", `"text"`, `[{}]`, `[null]`}
		if route != "POST /api/cities/3/operations/memory_write" {
			wrong = append(wrong, "{}")
		}
		if right != "" && right[0] == '{' {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal([]byte(right), &fields)
			for name := range fields { // each field that is always there, one after the other
				if name == "command_id" || route == "GET /api/cities/3" && name == "map" {
					continue
				}
				less := map[string]json.RawMessage{}
				for n, v := range fields {
					if n != name {
						less[n] = v
					}
				}
				wrong = append(wrong, data(less))
			}
		}
		for _, answer := range wrong {
			g.set(route, answer)
			for _, line := range all {
				p.fails(NoServer, "does not know", line...)
				if out, _, number := p.types(append(line, "--json")...); number != NoServer || !strings.HasPrefix(out, `{"error":`) {
					t.Errorf("%q with the answer %s: as data it ends with %d and says %s", line, answer, number, out)
				}
			}
		}
		g.set(route, right)
		if !had {
			delete(g.answers, route)
		}
	}
	g.set("GET /api/key", `{"login":"","name":"x"}`)
	p.fails(NoServer, "does not know", "login")
	// A newer game may say more, and a list may be empty in two ways.
	g.set("GET /api/cities/3/data/me", strings.Replace(data(mine(5)), "{", `{"nobody_knows_this":[1],`, 1))
	p.works("status")
	g.set("GET /api/cities/3/data/me", strings.Replace(data(mine(5, standing)), `"place":"14"`, `"place":null`, 1))
	p.works("status")
	g.set("GET /api/cities/3/data/newest", `{"error":"a field of this name","more":1}`)
	p.works("show", "newest")
	g.set("GET /api/cities/3/data/newest", `{"error":"the city is broken"}`)
	p.fails(NoServer, "does not know", "show", "newest")
}

func TestAnEmptyValueIsNoChoice(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	for _, name := range filled {
		p.fails(BadLine, "--"+name+" has an empty value", "status", "--"+name, "")
		p.fails(BadLine, "--"+name+" has an empty value", "status", "--"+name+"=")
	}
	if seen := g.last(); len(seen) != 0 {
		t.Errorf("a line with an empty value was sent: %+v", seen)
	}
}

func TestWhatLooksLikeAnOptionIsNoValue(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	p.fails(BadLine, "--reason needs a value after it, and --by-hand looks like an option", append(command(), "--reason", "--by-hand")...)
	p.fails(BadLine, "type --city=--", "status", "--city", "--")
	if seen := g.last(); len(seen) != 0 {
		t.Errorf("it was sent: %+v", seen)
	}
	p.works(append(command(), "--reason=--by-hand")...)
	if seen := g.last(); seen[0].body["params"].(map[string]any)["reason"] != "--by-hand" {
		t.Errorf("the server sees %+v", seen)
	}
	// -h asks for help where no value can stand, and is a value everywhere else.
	for _, line := range [][]string{{"-h"}, {"run", "-h"}, {command()[0], "-h"}} {
		if out := p.works(line...); !strings.Contains(out, "delivery ") {
			t.Errorf("%q says %q", line, out)
		}
	}
	p.works("memory", "set", "k", "-h")
	if seen := g.last(); len(seen) != 1 || seen[0].body["value"] != "-h" {
		t.Errorf("-h as a value arrives as %+v", seen)
	}
	p.works(append(command(), "--reason", "-h")...)
}

// TestEveryErrorIsDataForAProgram, also when the line itself cannot be read.
func TestEveryErrorIsDataForAProgram(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	for _, line := range [][]string{{"status", "--foo", "--json"}, {"status", "--json=1", "--json"}, {"status", "--city", "--json"}, {"fly", "--json"}, {"--json", "status", "--city"}, {"help", "fly", "--json"}} {
		out, complaint, number := p.types(line...)
		var said struct{ Error string }
		if err := json.Unmarshal([]byte(out), &said); err != nil || said.Error == "" || complaint != "" || number != BadLine {
			t.Errorf("%q ends with %d and says %q, %q", line, number, out, complaint)
		}
	}
	p.fails(BadLine, "is too much", "status", "--", "--json")
}

func TestTheHelpAsData(t *testing.T) {
	g := newGame(t)
	p := newPlayer(t, g)
	var all struct {
		Calls []struct {
			Usage, Text string
			Params      []struct {
				Name, Text string
				Values     []string
			}
			Options []struct{ Name, Text string }
		}
		Data []struct{ Name, Text string }
	}
	read := func(line ...string) {
		t.Helper()
		all.Calls, all.Data = nil, nil
		if err := json.Unmarshal([]byte(p.works(line...)), &all); err != nil {
			t.Error(err)
		}
	}
	read("help", "--json")
	if len(all.Calls) != len(own)+len(table()) || len(all.Data) != len(calls.Data) || len(ownNames) != len(own) {
		t.Errorf("the help holds %d calls and %d data", len(all.Calls), len(all.Data))
	}
	read(append([]string{"help", "--json"}, calls.Commands[0].Words...)...)
	if len(all.Calls) != 1 || all.Calls[0].Usage != Usage(calls.Commands[0]) || len(all.Calls[0].Params) != len(calls.Commands[0].Params) || all.Data != nil {
		t.Errorf("the help of one command is %+v", all)
	}
	read("run", "--help", "--json")
	if len(all.Calls) != 1 || len(all.Calls[0].Options) != len(runHelp()) {
		t.Errorf("the help of a run is %+v", all)
	}
	read("help", "show", "--json")
	if len(all.Calls) != 1 || len(all.Data) != len(calls.Data) {
		t.Errorf("the help of show is %+v", all)
	}
}

func TestWhatAnotherPlayerWritesDoesNotReachTheTerminal(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set("GET /api/cities", data([]deliveryapi.CityEntry{{City: "3", Name: "a\x1b[31mb", CompanyName: "c\x1b[2Jd"}}))
	g.set("POST /api/cities/3/commands", `403 {"error":"no\u001b]0;title\u0007 at all"}`)
	for _, line := range [][]string{{"cities"}, {"use", "3"}, command()} {
		out, complaint, _ := p.types(line...)
		if strings.ContainsAny(out+complaint, "\x1b\x07") || !strings.Contains(out+complaint, "·") {
			t.Errorf("%q says %q, %q", line, out, complaint)
		}
	}
}

func TestChangesShowsWhatChangedInTheCompany(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	further, arrived := driving, driving
	further.Fuel--
	arrived.Road, arrived.Route, arrived.Place, arrived.Fuel = nil, nil, ptr("9"), 990
	loaded := arrived
	loaded.Orders, loaded.CargoWeight = []string{"12"}, 1200
	both := loaded
	both.Orders = []string{"12", "15"}
	tick := func(n int64, me *deliveryapi.Me, paid ...int64) deliveryapi.TickChange {
		t := deliveryapi.TickChange{Tick: n, Me: me}
		for _, amount := range paid {
			t.Events = append(t.Events, deliveryapi.Event{Name: "payment", Kind: ptr("fuel"), Amount: ptr(amount)})
		}
		return t
	}
	// The drivers are paid at every tick, which is no news. 480 are paid for fuel, and 40 are borrowed at last. A day ends with
	// the tick 3405, and everything of today is 0 again.
	after := func(cash, today, owed int64, cars ...deliveryapi.MyCar) *deliveryapi.Me {
		me := mine(cash, cars...)
		me.Today = deliveryapi.Money{RunningCosts: today, Fuel: today}
		me.Owed = owed
		return &me
	}
	g.set("GET /api/cities/3/changes", changed(3409, tick(3401, after(12480, 0, 0, standing, driving)), tick(3402, after(12479, 0, 0, standing, further)),
		tick(3403, nil), tick(3404, after(11997, 480, 0, standing, arrived), -480), tick(3405, after(11996, 0, 0, arrived)),
		tick(3406, after(11995, 0, 0, loaded)), tick(3407, after(11994, 0, 0, both)), tick(3408, after(0, 0, 40, both), -12033)))
	want := `tick 3_401  cash 12_480
tick 3_401  car 1 stands at place 14 · fuel 90 of 100
tick 3_401  car 2 drives to place 9, with no driver · fuel 1_000 of 2_000
tick 3_404  payment of -480 (fuel)
tick 3_404  cash 11_997
tick 3_404  car 2 stands at place 9, with no driver · fuel 990 of 2_000
tick 3_405  car 1 is gone
tick 3_406  car 2 stands at place 9, with no driver · carries 1_200 kg for order 12 · fuel 990 of 2_000
tick 3_407  car 2 stands at place 9, with no driver · carries 1_200 kg for orders 12, 15 · fuel 990 of 2_000
tick 3_408  payment of -12_033 (fuel)
tick 3_408  cash 0 · owes 40
That is up to tick 3_409. With --json you also get where every car was. To go on from here: delivery changes --since 3409
`
	if out := p.works("changes", "--since", "3400"); out != want {
		t.Errorf("changes says\n%s", out)
	}
}

// TestTheMoneyOfABidIsPutAside: no payment says so, and the cash is less all the same.
func TestTheMoneyOfABidIsPutAside(t *testing.T) {
	was, now := mine(12480), mine(2480)
	now.Held, now.Owed = 10000, 500
	if got := news(&was, &now, nil); len(got) != 1 || got[0] != "cash 2\u202f480 · held for bids 10\u202f000 · owes 500" {
		t.Errorf("after a bid it says %q", got)
	}
	if got := news(&now, &now, nil); len(got) != 0 {
		t.Errorf("when nothing changed it says %q", got)
	}
}

func TestTheDaysSayWhereTheMoneyWent(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set("GET /api/cities/3/data/me.days", data([]deliveryapi.Day{
		{Day: 56, Money: deliveryapi.Money{Income: 1540, DeliveryFees: 1540, Delivered: 9, RunningCosts: 420, Fuel: 88, Service: 92, Salaries: 240, Profit: 1120}, WealthBefore: 5000, Wealth: 6120, LoanLimit: 1000},
		{Day: 57, Money: deliveryapi.Money{RunningCosts: 725, Salaries: 240, Fines: 482, Interest: 3, Profit: -725}, WealthBefore: 6120, Wealth: 5395, Owed: 90, LoanLimit: 1000}}))
	want := `day  income  salaries  fuel  services  fines  interest  profit  wealth  owed
 56   1_540       240    88        92      0         0   1_120   6_120     0
 57       0       240     0         0    482         3    -725   5_395    90
`
	if out := p.works("show", "me.days"); out != want {
		t.Errorf("the days are\n%s", out)
	}
	g.set("GET /api/cities/3/data/me.days", data([]deliveryapi.Day{{Day: 56, Wealth: 9}, {Day: 57, Money: deliveryapi.Money{Licenses: 40000, CarsSold: 8000}, Wealth: 7}}))
	want = `day  income  salaries  fuel  services  fines  interest  profit  licenses  cars sold  wealth  owed
 56       0         0     0         0      0         0       0         0          0       9     0
 57       0         0     0         0      0         0       0    40_000      8_000       7     0
`
	if out := p.works("show", "me.days"); out != want {
		t.Errorf("days with a license and a sold car are\n%s", out)
	}
	if out := p.works("show", "me.days", "--json"); !strings.Contains(out, `"wealth_before"`) {
		t.Errorf("as data the days are\n%s", out)
	}
	g.set("GET /api/cities/3/data/me.days", `[]`)
	if out := p.works("show", "me.days"); strings.TrimSpace(out) == "" {
		t.Error("with no day it says nothing")
	}
}

func TestTheEnvironmentThatGoesFirstIsNamed(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	p.env["DELIVERY_CITY"] = "7"
	if out, note, number := p.types("use", "3"); number != Worked || !strings.Contains(out, "Now working in") || !strings.Contains(note, `DELIVERY_CITY is set in this terminal and goes first, so other calls here still go to "7"`) {
		t.Errorf("use ends with %d and says %q, %q", number, out, note)
	}
	for _, same := range []string{"3", "my-test-town"} {
		p.env["DELIVERY_CITY"] = same
		p.works("use", "3")
	}
	delete(p.env, "DELIVERY_CITY")
	p.in = goodKey
	p.env["DELIVERY_KEY"] = "dlv_other"
	if _, note, number := p.types("login"); number != Worked || !strings.Contains(note, "DELIVERY_KEY is set in this terminal and goes first") {
		t.Errorf("login ends with %d and says %q", number, note)
	}
	p.env["DELIVERY_KEY"] = goodKey
	p.works("login")
}

// TestACommandWhoseAnswerIsLost: nobody may take "I do not know" for "it was not done".
func TestACommandWhoseAnswerIsLost(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set("POST /api/cities/3/commands", `500 {"error":"the server has a problem"}`)
	g.set("POST /api/cities/3/operations/memory_write", `500 {"error":"the server has a problem"}`)
	g.set("POST /api/cities/3/operations/memory_read", `500 {"error":"the server has a problem"}`)
	p.fails(NoServer, "The game may have done it all the same", command()...)
	p.fails(NoServer, "The game may have done it all the same", "memory", "set", "a", "b")
	if _, note, _ := p.types("memory", "get", "a"); strings.Contains(note, "all the same") {
		t.Errorf("reading says %q", note)
	}
	g.Close()
	if _, note, number := p.types(command()...); number != NoServer || strings.Contains(note, "all the same") {
		t.Errorf("nobody was there, and it ends with %d and says %q", number, note)
	}
}

func TestOnlyACommandCanBeAskedAbout(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	p.fails(BadLine, "is no command", "can", "memory", "set", "a", "b")
	p.fails(BadLine, "is no command", "can", "cities")
	p.fails(BadLine, "there is no call", "can", "fly")
	if seen := g.last(); len(seen) != 0 {
		t.Errorf("it was sent: %+v", seen)
	}
}

// TestTheTerminalIsAsItWas after a run: a debugger that is ended leaves it as it set it.
func TestTheTerminalIsAsItWas(t *testing.T) {
	h := newAtHome(t, "plays")
	var order []string
	h.terminal = func() func() {
		if _, err := os.Stat(filepath.Join(h.home, "start.json")); err == nil {
			t.Error("the terminal is remembered only after the run began")
		}
		order = append(order, "remembered")
		return func() {
			if _, err := os.Stat(filepath.Join(h.home, "start.json")); err != nil {
				t.Error("the terminal is set back before the run")
			}
			if _, err := os.Stat(filepath.Join(h.home, "runner-is-alive")); err == nil {
				t.Error("the terminal is set back while the run still goes on")
			}
			order = append(order, "set back")
		}
	}
	h.types("run", h.has("main.py", "wait"), "--new", "--ticks", "5", "--python", h.self)
	if !slices.Equal(order, []string{"remembered", "set back"}) {
		t.Errorf("the terminal was %q", order)
	}
}

// TestNoProgramOfARunGetsTheKey, also not the one question to Python and the runner.
func TestNoProgramOfARunGetsTheKey(t *testing.T) {
	h := newAtHome(t, "plays")
	t.Setenv("DELIVERY_KEY", "dlv_from-the-terminal")
	t.Setenv("FAKE_TELLS", h.home)
	if _, note, number := h.types("run", h.has("main.py", "wait"), "--new", "--ticks", "5", "--python", h.self); number != Worked {
		t.Fatalf("it ends with %d: %s", number, note)
	}
	for _, part := range []string{"python", "runner", "program"} {
		if key, err := os.ReadFile(filepath.Join(h.home, "key-of-"+part)); err != nil || string(key) != "" {
			t.Errorf("the %s got the key %q, %v", part, key, err)
		}
	}
}

func TestARunnerThatIsBrokenIsNotStartedWithoutTheServer(t *testing.T) {
	h := newAtHome(t, "plays")
	run := []string{"run", h.has("main.py", "wait"), "--new", "--ticks", "5", "--python", h.self}
	if _, note, number := h.types(run...); number != Worked {
		t.Fatalf("it ends with %d: %s", number, note)
	}
	found, _ := filepath.Glob(filepath.Join(h.dir, "runners", "runner-*[^6]"))
	if len(found) != 1 {
		t.Fatalf("the runners are %q", found)
	}
	// A new file: Linux may still hold the old one as a program that runs.
	text, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(found[0]), os.WriteFile(found[0], append(text, 'x'), 0o700)); err != nil {
		t.Fatal(err)
	}
	h.fails(NoStart, "not any more as it was downloaded", append(run, "--offline")...)
	if _, note, number := h.types(run...); number != Worked || !strings.Contains(note, "Downloading") {
		t.Errorf("with the server it ends with %d: %s", number, note)
	}
}

// TestAPythonThatLeavesSomethingBehind: what the named Python started keeps its output open.
func TestAPythonThatLeavesSomethingBehind(t *testing.T) {
	h := newAtHome(t, "plays")
	t.Setenv("FAKE_CHILD", "yes")
	began := time.Now()
	if _, note, number := h.types("run", h.has("main.py", "wait"), "--new", "--ticks", "5", "--python", h.self); number != Worked || time.Since(began) > 15*time.Second {
		t.Errorf("after %v it ends with %d: %s", time.Since(began), number, note)
	}
}
