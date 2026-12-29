package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/localrun/fakes"
)

const goodKey = "dlv_the-key-of-ana"

// asked is one request as the made-up server saw it.
type asked struct {
	method, path, key string
	body              map[string]any
}

func ptr[T any](v T) *T { return &v }

func data(v any) string {
	text, _ := json.Marshal(v)
	return string(text)
}

var (
	standing = deliveryapi.MyCar{ID: "1", Place: ptr("14"), Fuel: 90, Tank: 100, Driver: ptr("1")}
	driving  = deliveryapi.MyCar{ID: "2", Road: ptr("5"), Fuel: 1000, Tank: 2000, Route: []string{"8", "9"}}
)

func mine(cash int64, cars ...deliveryapi.MyCar) deliveryapi.Me {
	return deliveryapi.Me{Company: "1", Cash: cash, Wealth: cash, Cars: cars}
}

func changed(newest int64, ticks ...deliveryapi.TickChange) string {
	return data(deliveryapi.Changes{Ticks: ticks, Newest: newest})
}

// game is a made-up server. It holds no rule of the game: it gives the answers the test wrote.
type game struct {
	*httptest.Server
	mu      sync.Mutex
	seen    []asked
	answers map[string]string // by method and path; "403 …" in front of an answer is its status
}

func newGame(t *testing.T) *game {
	g := &game{answers: map[string]string{
		"GET /api/key":    `{"login":"ana-k","name":"terminal"}`,
		"GET /api/cities": `[{"city":"3","name":"My test town!","company":"1","company_name":"Red Line","solo":true,"lobby":false,"companies":1,"left":false,"tick":3402,"day":57,"asleep":false},{"city":"7","name":"Twin","company":"4","company_name":"A","solo":true,"lobby":false,"companies":1,"left":false,"tick":1,"day":1,"asleep":true},{"city":"8","name":"twin","company":"5","company_name":"B","solo":true,"lobby":false,"companies":1,"left":false,"tick":2,"day":1,"asleep":false}]`,
		"GET /api/cities/3": data(deliveryapi.Picture{Name: "My test town!", City: deliveryapi.City{Tick: 3402, Day: 57}, Companies: []deliveryapi.Company{
			{ID: "1", Name: "Red Line", Colour: "#d64545"}, {ID: "2", Name: "Blue", Colour: "#0000ff"}}}),
		"GET /api/cities/3/data/me":      data(mine(12480, standing, driving)),
		"GET /api/cities/3/data/memory":  `[{"name":"plan","value":"go\u001b[31m","written_by":"cli","tick":5}]`,
		"GET /api/cities/3/data/newest":  `{"nobody_knows":[{"this":1}]}`,
		"GET /api/cities/3/data/city":    data(deliveryapi.City{Tick: 3402, Day: 57}),
		"POST /api/cities/3/commands":    `{"accepted":true,"command_id":"9"}`,
		"GET /api/cities/3/changes":      changed(3402, deliveryapi.TickChange{Tick: 3401, Events: []deliveryapi.Event{{Name: "idle", Car: ptr("2"), Why: ptr("arrived")}, {Name: "from_the_future", Car: ptr("1")}}}, deliveryapi.TickChange{Tick: 3402}),
		statusRoute:                      `[]`,
		"GET /api/cities/3/data/unknown": `404 {"error":"there is no readable data with this name"}`,
	}}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := asked{method: r.Method, path: r.URL.RequestURI(), key: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
		if text, _ := io.ReadAll(r.Body); len(text) > 0 {
			_ = json.Unmarshal(text, &a.body)
		}
		g.mu.Lock()
		g.seen = append(g.seen, a)
		answer, ok := g.answers[r.Method+" "+r.URL.Path]
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		status := 200
		switch {
		case a.key != "" && a.key != goodKey:
			status, answer = 401, `{"error":"the access key is not valid; make a new one in Settings"}`
		case a.key == "" && r.URL.Path != "/api/cities/3":
			status, answer = 401, `{"error":"sign in, or send an access key"}`
		case !ok && r.Method == "POST":
			answer = data(calls.Operations[slices.IndexFunc(calls.Operations, func(c calls.Call) bool { return strings.HasSuffix(r.URL.Path, "/"+c.Name) })].Answer)
			if answer == "null" { // an operation that answers with a list, which the game never sends as null
				answer = "[]"
			}
			if strings.HasSuffix(r.URL.Path, "/can") {
				answer = `{"accepted":true,"tick":7}`
			}
		case !ok:
			status, answer = 404, `{"error":"there is no such city"}`
		default:
			_, _ = fmt.Sscanf(answer, "%d ", &status)
			if status != 200 {
				answer = answer[4:]
			}
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *game) set(route, answer string) { g.mu.Lock(); defer g.mu.Unlock(); g.answers[route] = answer }

// last returns the requests since the last time, and forgets them.
func (g *game) last() []asked {
	g.mu.Lock()
	defer g.mu.Unlock()
	seen := g.seen
	g.seen = nil
	return seen
}

// player is somebody at a terminal, with settings of their own.
type player struct {
	t   *testing.T
	env map[string]string
	in  string
	dir string
	ctx context.Context

	opened   []string  // the pages the browser got
	to       io.Writer // where the answers go in place of the terminal
	terminal func() func()
}

func newPlayer(t *testing.T, g *game) *player {
	return &player{t: t, env: map[string]string{"DELIVERY_SERVER": g.URL}, dir: t.TempDir(), ctx: t.Context()}
}

// types does one call, and returns what it printed and the number it ended with. No output ever
// shows a key.
func (p *player) types(args ...string) (out, complaint string, number int) {
	p.t.Helper()
	var o, e fakes.Screen
	a := App{In: strings.NewReader(p.in), Out: &o, Err: &e, Terminal: p.terminal, Env: func(n string) string { return p.env[n] }, Settings: filepath.Join(p.dir, "settings.json"), Version: "test",
		Runners: filepath.Join(p.dir, "runners"), Environ: os.Environ(), Browser: func(address string) error { p.opened = append(p.opened, address); return nil }}
	if p.to != nil {
		a.Out = p.to
	}
	number = a.Run(p.ctx, args)
	if strings.Contains(o.String()+e.String(), "dlv_") {
		p.t.Errorf("%q shows a key:\n%s%s", args, o.String(), e.String())
	}
	return strings.ReplaceAll(o.String(), "\u202f", "_"), e.String(), number
}

// works expects a call to end with 0, and returns what it printed.
func (p *player) works(args ...string) string {
	p.t.Helper()
	out, complaint, number := p.types(args...)
	if number != Worked || complaint != "" {
		p.t.Errorf("%q ends with %d: %s", args, number, complaint)
	}
	return out
}

// fails expects a call to end with a number, and its complaint to hold some words.
func (p *player) fails(number int, words string, args ...string) {
	p.t.Helper()
	out, complaint, got := p.types(args...)
	if got != number || !strings.Contains(complaint, words) || out != "" {
		p.t.Errorf("%q ends with %d and says %q, %q. It should end with %d and say %q", args, got, complaint, out, number, words)
	}
}

func signedIn(t *testing.T, g *game) *player {
	p := newPlayer(t, g)
	p.in = goodKey + "\n"
	p.works("login")
	p.works("use", "3")
	p.in = ""
	g.last()
	return p
}

func TestSigningInAndOut(t *testing.T) {
	g := newGame(t)
	p := newPlayer(t, g)
	p.fails(NotAllowed, "delivery login", "cities")
	p.in = "dlv_wrong\n"
	p.fails(NotAllowed, "not valid", "login")
	p.in = "no key at all\n"
	p.fails(BadLine, "not an access key", "login")
	p.in = "\n"
	p.fails(BadLine, "no access key", "login")
	if left, _ := os.ReadDir(p.dir); len(left) != 0 {
		t.Errorf("a login that failed left %v", left)
	}
	p.in = goodKey // a program may leave the end of the line out
	if out := p.works("login"); out != "Signed in as ana-k.\n" {
		t.Errorf("login says %q", out)
	}
	g.last()
	p.works("cities")
	if seen := g.last(); len(seen) != 1 || seen[0].key != goodKey {
		t.Errorf("after signing in the server sees %+v", seen)
	}
	p.works("logout")
	p.fails(NotAllowed, "delivery login", "cities")
	if text, _ := os.ReadFile(filepath.Join(p.dir, "settings.json")); strings.Contains(string(text), "dlv_") {
		t.Errorf("after signing out the settings are %s", text)
	}
}

func TestAKeyGoesOnlyToTheServerItBelongsTo(t *testing.T) {
	g, other := newGame(t), newGame(t)
	p := signedIn(t, g)
	p.fails(NotAllowed, "not signed in", "cities", "--server", other.URL)
	p.env["DELIVERY_KEY"] = goodKey
	p.fails(NotAllowed, "not signed in", "cities", "--server", other.URL)
	p.env["DELIVERY_SERVER"] = other.URL
	delete(p.env, "DELIVERY_KEY")
	p.fails(NotAllowed, "not signed in", "cities")
	for _, a := range other.last() {
		if a.key != "" {
			t.Errorf("the other server got the key %q", a.key)
		}
	}
	// The key and the city in the environment win over the settings.
	p.env = map[string]string{"DELIVERY_SERVER": g.URL, "DELIVERY_KEY": "dlv_other", "DELIVERY_CITY": "9"}
	g.last()
	p.fails(NotAllowed, "not valid", "show", "me")
	if seen := g.last(); len(seen) != 1 || seen[0].path != "/api/cities/9/data/me" || seen[0].key != "dlv_other" {
		t.Errorf("the server sees %+v", seen)
	}
}

func TestChoosingACity(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	for _, name := range []string{"my-test-town", "My test town!", "MY TEST TOWN", "3"} {
		p.works("use", "7")
		if out := p.works("use", name); out != "Now working in the city \"My test town!\".\n" {
			t.Errorf("use %q says %q", name, out)
		}
		g.last()
		p.works("show", "me")
		if seen := g.last(); len(seen) != 1 || seen[0].path != "/api/cities/3/data/me" {
			t.Errorf("after use %q the server sees %+v", name, seen)
		}
	}
	p.fails(BadLine, "7 or 8", "use", "twin")
	p.fails(BadLine, `no city "riverton"`, "use", "riverton")
	p.fails(BadLine, "name a city", "use")
	p.works("--city", "my-test-town", "show", "me")
	p.fails(BadLine, "7 or 8", "show", "me", "--city", "twin")
	if out := p.works("cities"); !strings.Contains(out, "*   3") || !strings.Contains(out, "asleep") {
		t.Errorf("cities says\n%s", out)
	}
	p.dir = t.TempDir()
	p.env["DELIVERY_KEY"] = goodKey
	p.fails(BadLine, "choose a city", "show", "me")
}

// example makes the words and the value of one parameter, for any kind the description has.
func example(p calls.Param) (string, any) {
	switch p.Kind {
	case "int":
		return "-5", float64(-5)
	case "bool":
		return "yes", true
	case "enum":
		return p.Values[0], p.Values[0]
	case "list":
		if p.Of == "shape" {
			return `[{"a":1}]`, []any{map[string]any{"a": float64(1)}}
		}
		return "", []any{}
	case "shape", "any":
		return `{"a":1}`, map[string]any{"a": float64(1)}
	}
	return "14", "14"
}

// TestEveryCallOfTheTable types every command and every operation of the generated table, in the
// order of the values and by their names, and looks at what the server gets.
func TestEveryCallOfTheTable(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	for i, c := range slices.Concat(calls.Commands, calls.Operations) {
		if _, ok := special[c.Name]; ok {
			continue
		}
		args := []string{c.Words[0]}
		want := map[string]any{}
		if c.Thing != "" {
			args = append(args, "2")
			want[c.Thing] = "2"
		}
		args = append(args, c.Words[1:]...)
		byName := slices.Clone(args)
		for _, x := range c.Params {
			if x.Kind == "command" {
				inner := calls.Commands[0]
				words := []string{inner.Words[0]}
				of := map[string]any{}
				if inner.Thing != "" {
					words = append(words, "2")
					of[inner.Thing] = "2"
				}
				words = append(words, inner.Words[1:]...)
				for _, y := range inner.Params {
					text, v := example(y)
					words = append(words, text)
					of[y.Name] = v
				}
				args, byName = append(args, words...), append(byName, words...)
				want[x.Name] = map[string]any{"name": inner.Name, "params": of}
				continue
			}
			text, v := example(x)
			args, byName = append(args, text), append(byName, "--"+strings.ReplaceAll(x.Name, "_", "-"), text)
			want[x.Name] = v
		}
		path, body := "/api/cities/3/operations/"+c.Name, want
		if i < len(calls.Commands) {
			path, body = "/api/cities/3/commands", map[string]any{"name": c.Name, "params": want}
		}
		for _, line := range [][]string{args, byName} {
			p.works(line...)
			if seen := g.last(); len(seen) != 1 || seen[0].method != "POST" || seen[0].path != path || !reflect.DeepEqual(seen[0].body, body) {
				t.Errorf("%q: the server sees %+v, and not %v at %s", line, seen, body, path)
			}
		}
	}
}

func command() []string {
	c := calls.Commands[0]
	args := []string{c.Words[0], "2"}
	args = append(args, c.Words[1:]...)
	for _, x := range c.Params {
		text, _ := example(x)
		args = append(args, text)
	}
	return args
}

func TestWhatACommandEndsWith(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	if out := p.works(append(command(), "--reason", "trying it by hand")...); out != "accepted\n" {
		t.Errorf("it says %q", out)
	}
	if seen := g.last(); seen[0].body["params"].(map[string]any)["reason"] != "trying it by hand" {
		t.Errorf("the server sees %+v", seen)
	}
	if out := p.works(append([]string{"--json"}, command()...)...); out != `{"accepted":true,"command_id":"9"}`+"\n" {
		t.Errorf("as data it says %q", out)
	}
	for answer, want := range map[string]string{
		`{"accepted":false,"code":"no_route"}`:       "refused: no_route. " + calls.Codes["no_route"] + "\n",
		`{"accepted":false,"code":"not_yet_\u001b"}`: "refused: not_yet_·\n",
		`{"accepted":false}`:                         "refused: no reason was given\n",
	} {
		g.set("POST /api/cities/3/commands", answer)
		if out, _, number := p.types(command()...); out != want || number != Refused {
			t.Errorf("%s: it ends with %d and says %q", answer, number, out)
		}
		if out, _, number := p.types(append(command(), "--json")...); strings.Count(out, "\n") != 1 || number != Refused {
			t.Errorf("%s: as data it ends with %d and says %q", answer, number, out)
		}
	}
	g.set("POST /api/cities/3/operations/can", `{"accepted":false,"code":"wrong_place","tick":7,"trip":{"stops":[{"business":"4","place":"9","ticks":3,"load":[]}],"ticks":4,"route_length":30,"fuel":240,"in_time":true,"spare":50}}`)
	if out, _, number := p.types(append([]string{"can"}, command()...)...); !strings.Contains(out, "\ntrip\n  stops\n    business  place  ticks  load\n") || number != Refused {
		t.Errorf("can ends with %d and says %q", number, out)
	}
	g.set("POST /api/cities/3/operations/can", `{"accepted":false,"code":"no_route","tick":7}`)
	if out, _, number := p.types(append([]string{"can"}, command()...)...); !strings.HasPrefix(out, "it would be refused: no_route.") || number != Refused {
		t.Errorf("can ends with %d and says %q", number, out)
	}
	g.set("POST /api/cities/3/operations/can", `{"accepted":true,"tick":7,"ticks":12}`)
	if out := p.works(append([]string{"can"}, command()...)...); out != "accepted  yes\ntick      7\nticks     12\n" {
		t.Errorf("can says %q", out)
	}
	for _, a := range g.last() {
		if strings.HasSuffix(a.path, "/can") && a.body["command"] == nil {
			t.Errorf("can sent %+v", a)
		}
	}
	// An error is data too, and a server that is away is never "it worked".
	g.set("POST /api/cities/3/commands", `403 {"error":"you have no company in this city"}`)
	if out, complaint, number := p.types(append(command(), "--json")...); out != `{"error":"you have no company in this city"}`+"\n" || complaint != "" || number != NotAllowed {
		t.Errorf("an error as data ends with %d and says %q, %q", number, out, complaint)
	}
	g.Close()
	p.fails(NoServer, "does not answer", "show", "me")
}

// The game got a new version, and this CLI is too old for it. Every call says so, once, and nothing is done.
func TestACLIThatIsTooOld(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	const no = `400 {"error":"this was made for version 1 of the player API. Get the new CLI","code":"tool_too_old"}`
	for _, route := range []string{"GET /api/key", "GET /api/cities", "GET /api/cities/3", "GET /api/cities/3/data/me", "GET /api/cities/3/data/city", "GET /api/cities/3/changes", "POST /api/cities/3/commands", "GET /api/runners", statusRoute} {
		g.set(route, no)
	}
	file := filepath.Join(p.dir, "main.py")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_PYTHON", "3 14")
	for _, line := range [][]string{command(), {"cities"}, {"use", "3"}, {"status"}, {"show", "me"}, {"changes"}, {"code", "status"}, {"run", file, "--new", "--python", self}} {
		_ = g.last()
		out, note, number := p.types(line...)
		if number != Unfit || out != "" || !strings.HasSuffix(note, "delivery: this was made for version 1 of the player API. Get the new CLI\n") {
			t.Errorf("%v ends with %d and says %q, %q", line, number, out, note)
		}
		if seen := g.last(); len(seen) != 1 {
			t.Errorf("%v asks the game %d times", line, len(seen))
		}
	}
	if out, _, number := p.types(append(command(), "--json")...); number != Unfit || out != `{"code":"tool_too_old","error":"this was made for version 1 of the player API. Get the new CLI"}`+"\n" {
		t.Errorf("as data it ends with %d and says %q", number, out)
	}
}

// What the CLI says about itself is said without any server.
func TestTheVersion(t *testing.T) {
	p := &player{t: t, env: map[string]string{"DELIVERY_SERVER": "http://127.0.0.1:1"}, dir: t.TempDir(), ctx: t.Context()}
	if out, want := p.works("version"), fmt.Sprintf("Made for version %d of the player API.\n", deliveryapi.APIVersion); !strings.HasPrefix(out, "delivery ") || !strings.HasSuffix(out, want) {
		t.Errorf("it says %q", out)
	}
	var said struct {
		Version string
		API     int
	}
	if out := p.works("version", "--json"); json.Unmarshal([]byte(out), &said) != nil || said.API != deliveryapi.APIVersion || said.Version == "" {
		t.Errorf("as data it says %q", out)
	}
}

func TestAnyTextCanBeAValue(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	for _, value := range []string{"-5", "two words", "two\nlines", "Київ 🚚", "", `{"a": "b"}`, "=x", "-"} {
		p.works("memory", "set", "plan", value)
		if seen := g.last(); len(seen) != 1 || seen[0].body["value"] != value {
			t.Errorf("%q arrives as %+v", value, seen)
		}
	}
	p.works("memory", "set", "--", "--name", "--json")
	if seen := g.last(); seen[0].body["name"] != "--name" || seen[0].body["value"] != "--json" {
		t.Errorf("after -- the server sees %+v", seen)
	}
	p.works("memory", "set", "plan", "--value=--json")
	if seen := g.last(); seen[0].body["value"] != "--json" {
		t.Errorf("after = the server sees %+v", seen)
	}
}

func TestALineThatCannotBeReadSaysHowItIsTyped(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	first := calls.Commands[0]
	for words, args := range map[string][]string{
		"there is no call \"fly\"":    {"fly"},
		"These begin with":            {first.Words[0]},
		"is missing":                  {"memory", "set", "plan"},
		"is too much":                 {"memory", "get", "plan", "more"},
		"no --colour":                 {"cities", "--colour", "red"},
		"no --colour and no --size":   {"show", "me", "--colour", "red", "--size", "1"},
		"--city needs a value":        {"status", "--city"},
		"stands alone":                {"cities", "--json=yes"},
		"say what to show: city, ":    {"show"},
		"\"now\" is too much":         {"status", "now"},
		"must be a whole number":      {"changes", "--since", "yesterday"},
		"not the address of a server": {"cities", "--server", "x/y"},
		"no --reason":                 {"show", "me", "--reason", "why not"},
		"a command belongs after it":  {"can"},
		"There is no readable data":   nil,
	} {
		if args != nil {
			p.fails(BadLine, words, args...)
		}
	}
	p.fails(BadLine, "there is no readable data", "show", "unknown")
	if seen := g.last(); len(seen) != 1 {
		t.Errorf("a line that cannot be read was sent: %+v", seen)
	}
}

func TestLookingAround(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	want := `My test town! · day 57, tick 3_402
Company  Red Line  one of 2 companies
Wealth   12_480    cash 12_480
Cars     car 1     stands at place 14 · fuel 90 of 100
         car 2     drives to place 9, with no driver · fuel 1_000 of 2_000
Code     none      no repository is connected
`
	if out := p.works("status"); out != want {
		t.Errorf("status says\n%s", out)
	}
	owing := mine(0)
	owing.Wealth, owing.Owed = -330, 330
	was := g.answers["GET /api/cities/3/data/me"]
	g.set("GET /api/cities/3/data/me", data(owing))
	if out := p.works("status"); !strings.Contains(out, "Wealth   -330      cash 0 · owes 330\n") {
		t.Errorf("with a loan status says\n%s", out)
	}
	g.set("GET /api/cities/3/data/me", was)
	var data struct{ Me struct{ Cash int } }
	if err := json.Unmarshal([]byte(p.works("status", "--json")), &data); err != nil || data.Me.Cash != 12480 {
		t.Errorf("status as data: %+v, %v", data, err)
	}
	if out := p.works("show", "newest"); out != "nobody knows\n  this\n     1\n" {
		t.Errorf("data that is new to the CLI is shown as\n%s", out)
	}
	if out := p.works("memory", "list"); !strings.Contains(out, "plan  go·[31m  cli") {
		t.Errorf("the memory is shown as\n%s", out)
	}
	out := p.works("changes", "--since", "3400")
	if !strings.Contains(out, "tick 3_401  car 2 is free (arrived)\n") || !strings.Contains(out, `from_the_future {"car":"1"}`) || !strings.Contains(out, "--since 3402") {
		t.Errorf("changes says\n%s", out)
	}
	g.last()
	p.works("changes")
	if seen := g.last(); len(seen) != 2 || seen[1].path != "/api/cities/3/changes?since=3302" {
		t.Errorf("without a tick the server sees %+v", seen)
	}
}

// TestTheNewsOfTheOwnCompany: a value that is yes or no may stand alone as an option.
func TestTheNewsOfTheOwnCompany(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	for _, line := range [][]string{{"--own"}, {"--own=yes"}, {"--own", "--json"}, {"--own=no"}} {
		g.last()
		out := p.works(append([]string{"changes", "--since", "3400"}, line...)...)
		want := "/api/cities/3/changes?since=3400&own=true"
		if line[0] == "--own=no" {
			want = "/api/cities/3/changes?since=3400"
		}
		if seen := g.last(); len(seen) != 1 || seen[0].path != want {
			t.Errorf("with %q the server sees %+v", line, seen)
		}
		if len(line) == 1 && line[0] != "--own=no" && !strings.HasSuffix(out, "up to tick 3_402. To go on from here: delivery changes --own --since 3402\n") {
			t.Errorf("with %q it says\n%s", line, out)
		}
	}
	if _, complaint, number := p.types("changes", "--own=perhaps"); number != BadLine || !strings.Contains(complaint, "yes or no") {
		t.Errorf("perhaps is answered with %d %q", number, complaint)
	}
}

func TestFollowingGoesOnFromTheNewestTickUntilItIsStopped(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	p.ctx = ctx
	n := 3402
	next := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/cities/3/data/city" {
			_, _ = io.WriteString(w, data(deliveryapi.City{Tick: 3402}))
			return
		}
		if got := r.URL.Query().Get("since"); got != fmt.Sprint(n) {
			t.Errorf("it asks since %s, and the newest tick was %d", got, n)
		}
		if n == 3405 {
			stop()
		}
		n++
		_, _ = io.WriteString(w, changed(int64(n), deliveryapi.TickChange{Tick: int64(n), Events: []deliveryapi.Event{{Name: "idle", Car: ptr("1"), Why: ptr("arrived")}}}))
	}
	g.Config.Handler = http.HandlerFunc(next)
	out, complaint, number := p.types("changes", "--follow")
	if number != Stopped || complaint != "" || strings.Count(out, "car 1 is free") < 3 {
		t.Errorf("it ends with %d and says %q, %q", number, out, complaint)
	}
}

func TestTheHelpNamesEveryCall(t *testing.T) {
	g := newGame(t)
	p := newPlayer(t, g)
	all := p.works("help")
	if p.works() != all || p.works("--help") != all || p.works("-h") != all {
		t.Error("there is more than one help")
	}
	for _, c := range table() {
		if !strings.Contains(all, Usage(c)) {
			t.Errorf("the help has no %q", Usage(c))
		}
		one := p.works(append([]string{"help"}, c.Words...)...)
		if !strings.Contains(one, c.Text) {
			t.Errorf("the help of %q is %q", c.Words, one)
		}
		for _, x := range c.Params {
			if !isCode(x) && !strings.Contains(one, x.Text) { // the help of code speaks of a folder
				t.Errorf("the help of %q does not say what %s is", c.Words, x.Name)
			}
		}
	}
	for name, o := range own {
		if !strings.Contains(all, o.usage) || !strings.Contains(p.works(name, "--help"), o.text) {
			t.Errorf("the help says nothing about %q", name)
		}
	}
	c := calls.Commands[0]
	if one := p.works(c.Words[0], "2", c.Words[1], "--help"); !strings.Contains(one, c.Text) {
		t.Errorf("with an id in it the help is %q", one)
	}
	p.fails(BadLine, "no call", "help", "fly")
	if len(g.last()) != 0 {
		t.Error("the help asks the server")
	}
}

// TestNoCommandOfTheGameIsWrittenByHand: what the game can do comes from the generated table alone.
func TestNoCommandOfTheGameIsWrittenByHand(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		text, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range calls.Commands {
			for _, name := range []string{`\b` + regexp.QuoteMeta(c.Name) + `\b`, `"` + strings.Join(c.Words, " ") + `"`, `"` + c.Words[len(c.Words)-1] + `"`} {
				if regexp.MustCompile(name).Match(text) {
					t.Errorf("%s names the command %s", f, c.Name)
				}
			}
		}
	}
}

func TestOwnCitiesGoFirstAndLobbiesAreNamed(t *testing.T) {
	g := newGame(t)
	p := signedIn(t, g)
	g.set("GET /api/cities", data([]deliveryapi.CityEntry{
		{City: "9", Name: "Riverton", Lobby: true, Companies: 2},
		{City: "3", Name: "Riverton", Company: "1", CompanyName: "Red Line", Companies: 1},
		{City: "4", Name: "Hilltop", Company: "1", CompanyName: "Red Line", Lobby: true, Companies: 1},
		{City: "5", Name: "Old Town", Company: "2", CompanyName: "Red Line", Left: true},
	}))
	if out := p.works("use", "riverton"); !strings.Contains(out, "Riverton") {
		t.Errorf("use says %q", out)
	}
	out := p.works("cities")
	for _, want := range []string{"listed lobby, you are not in it", "lobby, not started", "you left it"} {
		if !strings.Contains(out, want) {
			t.Errorf("cities does not say %q: %s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "*") && !strings.Contains(line, "3") {
			t.Errorf("another city was chosen: %s", line)
		}
	}
}
