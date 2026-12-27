// Package fakes plays the runner and Python for the tests of a local run, so these need neither. Go is there
// when they run, and it builds real programs with a small library that Library writes.
// Only tests use it: the binary of the test starts itself again in one of the two parts.
package fakes

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

// Play is called first in TestMain. It plays the part this process was started for, and says false
// when it was started for the tests. What each part does is said by a word: for the runner in
// FAKE_RUNNER, for a program in its start file. FAKE_PYTHON is the version Python says, and FAKE_GO the one Go
// says. FAKE_LIBRARY is the folder of the Go library that the runner names.
func Play() (status int, played bool) {
	if home := os.Getenv("FAKE_TELLS"); home != "" && len(os.Args) != 2 {
		part := map[int]string{1: "runner", 3: "python", 4: "program"}[len(os.Args)]
		_ = os.WriteFile(filepath.Join(home, "key-of-"+part), []byte(os.Getenv("DELIVERY_KEY")), 0o600)
	}
	switch {
	case os.Getenv("FAKE_CHILD") == "child":
		time.Sleep(30 * time.Second)
		return 0, true
	case len(os.Args) == 4 && os.Args[1] == "-m":
		return fakeProgram(os.Args[3]), true
	case len(os.Args) == 3 && os.Args[1] == "-c":
		fmt.Println(os.Getenv("FAKE_PYTHON"))
		if os.Getenv("FAKE_CHILD") != "" {
			child := exec.Command(os.Args[0])
			child.Env = append(os.Environ(), "FAKE_CHILD=child")
			child.Stdout = os.Stdout
			_ = child.Start()
		}
		return 0, true
	case len(os.Args) == 3 && os.Args[1] == "env" && os.Args[2] == "GOVERSION":
		says, breaks := strings.CutSuffix(os.Getenv("FAKE_GO"), "!")
		if here, _ := os.Getwd(); !same(here, os.TempDir()) {
			says = "" // in the folder of a program Go may be another one, and get it first
		}
		fmt.Println(says)
		return map[bool]int{true: 1}[breaks], true
	case len(os.Args) > 2 && os.Args[1] == "env": // a newer Go is on its way, and does not come
		told := make(chan os.Signal, 1)
		signal.Notify(told, os.Interrupt)
		fmt.Fprintln(os.Stderr, "go: downloading go1.99 (here)")
		<-told
		_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_HOME"), "go-was-told"), nil, 0o600)
		return 1, true
	case len(os.Args) == 1 && os.Getenv("FAKE_RUNNER") != "":
		return fakeRunner(os.Getenv("FAKE_RUNNER")), true
	}
	return 0, false
}

// Library writes a client library for Go into a folder. Its programs wait until the game is over.
func Library(folder string) error {
	return errors.Join(
		os.WriteFile(filepath.Join(folder, "go.mod"), []byte("module github.com/oduvan/simgit-delivery-go\n\ngo 1.24\n"), 0o600),
		os.WriteFile(filepath.Join(folder, "delivery.go"), []byte(`package delivery

import (
	"io"
	"net"
	"os"
	"strings"
)

func Run() {
	where, _, _ := strings.Cut(strings.TrimPrefix(os.Getenv("DELIVERY_SOCKET"), "tcp://"), "/")
	conn, err := net.Dial("tcp", where)
	if err != nil {
		panic(err)
	}
	_, _ = io.Copy(io.Discard, conn)
}
`), 0o600))
}

// Screen is what a terminal shows. As a terminal does, it takes what several programs write at once.
type Screen struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (s *Screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(p)
}

func (s *Screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

func ptr[T any](v T) *T { return &v }

func same(a, b string) bool {
	one, err := os.Stat(a)
	two, err2 := os.Stat(b)
	return err == nil && err2 == nil && os.SameFile(one, two)
}

// fakeRunner speaks as the runner does. It holds no rule of the game. While it runs, a file with
// its name lies in FAKE_HOME: one that stays was not ended in order.
func fakeRunner(does string) int {
	alive := filepath.Join(os.Getenv("FAKE_HOME"), "runner-is-alive")
	_ = os.WriteFile(alive, []byte(strconv.Itoa(os.Getpid())), 0o600)
	defer func() { _ = os.Remove(alive) }()
	var mu sync.Mutex
	tell := func(m deliveryapi.RunnerMessage) {
		mu.Lock()
		defer mu.Unlock()
		line, _ := json.Marshal(m)
		fmt.Println(string(line))
	}
	input := bufio.NewReader(os.Stdin)
	line, err := input.ReadBytes('\n')
	var start deliveryapi.RunnerStart
	if err != nil || json.Unmarshal(line, &start) != nil {
		return 3
	}
	_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_HOME"), "start.json"), line, 0o600)
	over := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, input); close(over) }()
	switch does {
	case "silent":
		<-over
		return 0
	case "refuses":
		tell(deliveryapi.RunnerMessage{Type: "error", Text: ptr("the seed must be a \x1b[31mnumber")})
		return 2
	case "does not fit":
		tell(deliveryapi.RunnerMessage{Type: "error", Text: ptr("this needs version 9 \x1b[31mof the player API"), Code: ptr("tool_too_new")})
		return 2
	case "is newer":
		tell(deliveryapi.RunnerMessage{Type: "error", Text: ptr("the game needs version 9 or a newer one"), Code: ptr("tool_too_old")})
		return 2
	case "cannot":
		tell(deliveryapi.RunnerMessage{Type: "error", Text: ptr("the disk is full")})
		return 1
	case "ends at once":
		return 1
	}

	tick := int64(0)
	web := http.NewServeMux()
	answer := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	paused := false
	web.HandleFunc("POST /api/run", func(w http.ResponseWriter, _ *http.Request) {
		paused = true
		answer(w, deliveryapi.LocalRun{Paused: true})
	})
	web.HandleFunc("GET /api/cities/1/data/city", func(w http.ResponseWriter, _ *http.Request) { answer(w, deliveryapi.City{Tick: 41}) })
	web.HandleFunc("GET /api/cities/1/data/me", func(w http.ResponseWriter, r *http.Request) {
		cash, _ := strconv.ParseInt(r.URL.Query().Get("company"), 10, 64)
		if !paused || does == "forgets the cash" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		me := deliveryapi.Me{Company: r.URL.Query().Get("company"), Cash: 1000 * cash}
		if cash == 2 { // the second company owes something
			me.Cash, me.AutomaticLoan.Owed = 0, 1040
		}
		answer(w, me)
	})
	page, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() { _ = http.Serve(page, web) }()

	ready := deliveryapi.RunnerMessage{Type: "ready", Address: ptr("http://" + page.Addr().String() + "/cities/1"), Seed: ptr("7"), Rules: ptr(int64(14)), Commit: ptr("c0mm1t"), Python: ptr("/the/library")}
	if from := start.StartingPoint; from != nil {
		ready.StartedFrom = ptr(fmt.Sprintf("from %s, day %d, tick %d", from.Name, from.Day, from.Tick))
	}
	if library := os.Getenv("FAKE_LIBRARY"); library != "" {
		ready.Go = &library
	}
	var lines []net.Listener
	var connected sync.WaitGroup
	for i := range start.Programs {
		company := strconv.Itoa(i + 1)
		line, _ := net.Listen("tcp", "127.0.0.1:0")
		lines = append(lines, line)
		ready.Programs = append(ready.Programs, deliveryapi.RunnerLine{Company: company, Socket: "tcp://" + line.Addr().String() + "/secret"})
		connected.Add(1)
		first := sync.OnceFunc(connected.Done)
		go func() {
			for {
				conn, err := line.Accept()
				if err != nil {
					return
				}
				tell(deliveryapi.RunnerMessage{Type: "program", Company: &company, Tick: &tick, Here: ptr(true)})
				first()
				if said, _ := io.ReadAll(conn); len(said) > 0 { // its last word, which takes a moment
					time.Sleep(100 * time.Millisecond)
					tell(deliveryapi.RunnerMessage{Type: "program_error", Company: &company, Tick: &tick, Text: ptr(string(said)), File: ptr("main.py"), Line: ptr(int64(1))})
				}
				tell(deliveryapi.RunnerMessage{Type: "program", Company: &company, Tick: &tick, Here: ptr(false)})
			}
		}()
	}
	if does == "is from the future" {
		ready.Programs = nil
	}
	tell(ready)
	if does == "breaks" {
		time.Sleep(50 * time.Millisecond)
		tell(deliveryapi.RunnerMessage{Type: "error", Text: ptr("the city is broken")})
		return 1
	}
	if does == "is gone" {
		time.Sleep(50 * time.Millisecond)
		return 1
	}
	if does != "waits for nobody" {
		here := make(chan struct{})
		go func() { connected.Wait(); close(here) }()
		select {
		case <-here:
		case <-over:
			return 0
		}
	}
	if does == "plays" || does == "forgets the cash" {
		one := ptr("1")
		tell(deliveryapi.RunnerMessage{Type: "event", Company: one, Tick: ptr(int64(0)), Event: &deliveryapi.Event{Name: "idle", Car: ptr("1"), Why: ptr("started")}})
		tell(deliveryapi.RunnerMessage{Type: "command", Company: one, Tick: ptr(int64(0)), Name: ptr("car.go_to"), Params: json.RawMessage(`{"car":"1","place":"14","reason":"near"}`), Answer: &deliveryapi.CommandAnswer{Accepted: true}})
		tell(deliveryapi.RunnerMessage{Type: "command", Company: one, Tick: ptr(int64(37)), Name: ptr("car.go_to"), Params: json.RawMessage(`{"car":"1","place":"99"}`), Answer: &deliveryapi.CommandAnswer{Code: ptr("no_route")}})
		tell(deliveryapi.RunnerMessage{Type: "program_error", Company: one, Tick: ptr(int64(37)), Text: ptr("Traceback")})
		tell(deliveryapi.RunnerMessage{Type: "log", Company: one, Tick: ptr(int64(37)), Text: ptr("a\nb\x1b[2J")})
		fmt.Println(`{"type":"event","company":"1","tick":38,"event":{"name":"idle","car":"9\u001b[31m","why":"started"}}`)
		fmt.Println(`{"type":"command","company":"77","tick":38,"name":"car.go_to","params":{"car":"9","place":"\u001b[2J1","reason":"a\u001b[31mb"}}`)
		fmt.Println(`{"type":"weather","tick":38,"rain":true}`)
		fmt.Println(`this is no message`)
		fmt.Println(`{"type":"event","tick":39}`)
		fmt.Println(`{"type":"program_error","company":"77","tick":39,"text":"nobody's"}`)
		fmt.Println(`{"type":"command","company":"77","tick":39,"name":"car.fly","params":{"high":true}}`)
	}
	if start.Until != nil {
		tick = *start.Until
		tell(deliveryapi.RunnerMessage{Type: "finished", Tick: &tick, Fingerprint: ptr("f1n6e2")})
	}
	<-over
	if does == "does not end" {
		select {}
	}
	return 0
}

// fakeProgram is what "python -m delivery <file>" does.
func fakeProgram(file string) int {
	what, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, "no such file:", file)
		return 9
	}
	does, more, _ := strings.Cut(strings.TrimSpace(string(what)), " ")
	if does == "crash" {
		status, _ := strconv.Atoi(more)
		return status
	}
	where, _, _ := strings.Cut(strings.TrimPrefix(os.Getenv("DELIVERY_SOCKET"), "tcp://"), "/")
	conn, err := net.Dial("tcp", where)
	if err != nil {
		fmt.Fprintln(os.Stderr, "no game:", err)
		return 8
	}
	switch does {
	case "say":
		fmt.Println(more)
		fmt.Fprintln(os.Stderr, "to the errors")
		fmt.Print("no end")
	case "environment":
		for _, name := range strings.Fields(more) {
			fmt.Printf("%s=%s.\n", name, os.Getenv(name))
		}
		here, _ := os.Getwd()
		fmt.Println("folder " + filepath.Base(here))
	case "ask":
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Println("you typed " + strings.TrimSpace(line))
	case "stubborn":
		signal.Ignore(os.Interrupt)
		_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_HOME"), "stubborn"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
	case "mistake":
		_, _ = fmt.Fprint(conn, "Traceback")
		return 1
	case "leave":
		_ = conn.Close()
		time.Sleep(time.Minute)
	case "crash-later":
		time.Sleep(200 * time.Millisecond)
		status, _ := strconv.Atoi(more)
		return status
	}
	_, _ = io.Copy(io.Discard, conn) // until the game is over
	return 0
}
