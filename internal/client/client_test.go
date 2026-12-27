package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

const key = "dlv_a-key-that-nobody-may-see"

func serve(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := New(s.URL, key, "delivery-cli/test")
	c.Pause = 0
	return c
}

// why checks what kind of error it is, and that it does not show the key.
func why(t *testing.T, err error, want Why) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Why != want {
		t.Errorf("the error is %v, and not of the kind %d", err, want)
	}
	if err != nil && strings.Contains(err.Error(), key) {
		t.Errorf("the error shows the key: %v", err)
	}
}

func answer(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text)
}

func TestAKeyGoesToItsServerAndNowhereElse(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("another server was asked, with %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	for _, status := range []int{301, 302, 307, 308} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+key {
				t.Errorf("its own server got %q", r.Header.Get("Authorization"))
			}
			http.Redirect(w, r, other.URL+"/api/key", status)
		})
		_, err := c.Get(t.Context(), "/api/key")
		why(t, err, NoAnswer)
	}

	for _, server := range []string{"http://game.example", "http://192.0.2.1:8080", "http://localhost.example", "http://127.0.0.1.nip.example", "http://127.0.0.1x.example"} {
		_, err := New(server, key, "test").Get(t.Context(), "/api/key")
		why(t, err, NotAllowed)
	}
}

func TestWhatIsNoAnswerOfTheGameIsAnError(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"a page of a web server": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "<h1>502 Bad Gateway</h1>")
		},
		"a page with the status 200": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<h1>Welcome</h1>") },
		"JSON that is cut":           func(w http.ResponseWriter, _ *http.Request) { answer(w, 200, `{"tick": 5`) },
		"an answer that breaks off": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			answer(w, 200, `{"tick": 5}`)
		},
		"a text that is JSON": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, `{"tick": 5}`)
		},
		"nothing":              func(w http.ResponseWriter, _ *http.Request) { answer(w, 200, "") },
		"a server that breaks": func(w http.ResponseWriter, _ *http.Request) { answer(w, 500, `{"error":"the server has a problem"}`) },
		"too many requests":    func(w http.ResponseWriter, _ *http.Request) { answer(w, 429, `{"error":"wait a moment"}`) },
		"a closed line":        func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		got, err := serve(t, h).Get(t.Context(), "/api/cities")
		if got != nil {
			t.Errorf("%s: it gives %s", name, got)
		}
		t.Run(name, func(t *testing.T) { why(t, err, NoAnswer) })
	}
	c := New("http://127.0.0.1:1", key, "test")
	_, err := c.Get(t.Context(), "/api/cities")
	why(t, err, NoAnswer)
}

func TestTheGameSaysWhy(t *testing.T) {
	for status, want := range map[int]Why{400: Wrong, 401: NotAllowed, 403: NotAllowed, 404: Wrong, 409: Wrong, 503: NoAnswer} {
		_, err := serve(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, status, `{"error":"this is why"}`) }).Get(t.Context(), "/api/x")
		why(t, err, want)
		if err.Error() != "this is why" {
			t.Errorf("%d: the error is %q", status, err)
		}
	}
}

// Every request says which version the CLI is. Without a fitting one nothing is tried again.
func TestAGameThatDoesNotFit(t *testing.T) {
	for _, code := range Unfits {
		var asked atomic.Int32
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			if said := r.Header.Get("Delivery-Tool"); said != fmt.Sprintf("cli %d", deliveryapi.APIVersion) {
				t.Errorf("%s %s says it is %q", r.Method, r.URL.Path, said)
			}
			answer(w, 400, `{"error":"this is why","code":"`+code+`"}`)
		})
		_, err := c.Get(t.Context(), "/api/x")
		why(t, err, Unfit)
		_, err = c.Send(t.Context(), "/api/x", struct{}{})
		why(t, err, Unfit)
		if e := (*Error)(nil); !errors.As(err, &e) || e.Code != code || e.Perhaps || e.Sentence != "this is why" {
			t.Errorf("the error is %+v", e)
		}
		if n := asked.Load(); n != 2 {
			t.Errorf("the game was asked %d times", n)
		}
	}
}

func TestACommandWhoseAnswerGotLostGoesOutAgainWithTheSameID(t *testing.T) {
	var mu sync.Mutex
	var ids []string
	lose := 0
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ids = append(ids, r.Header.Get("Delivery-Sender-Id"))
		if text, _ := io.ReadAll(r.Body); string(text) != `{"name":"car.halt"}` {
			t.Errorf("the body is %s", text)
		}
		if len(ids) <= lose {
			panic(http.ErrAbortHandler)
		}
		answer(w, 200, `{"accepted":true}`)
	})
	send := func(loses int) (string, []string, error) {
		mu.Lock()
		ids, lose = nil, loses
		mu.Unlock()
		got, err := c.Send(t.Context(), "/api/cities/1/commands", map[string]string{"name": "car.halt"})
		mu.Lock()
		defer mu.Unlock()
		return string(got), ids, err
	}
	got, ids, err := send(2)
	if err != nil || got != `{"accepted":true}` || len(ids) != 3 || ids[0] == "" || ids[0] != ids[1] || ids[1] != ids[2] {
		t.Errorf("it gives %s, %v, and the ids are %q", got, err, ids)
	}
	first := ids[0]
	_, ids, err = send(9)
	why(t, err, NoAnswer)
	if !mayBeDone(err) {
		t.Error("nothing says that the command may be done all the same")
	}
	if len(ids) != 3 || ids[0] == first {
		t.Errorf("the next command went out %d times, with %q after %q", len(ids), ids, first)
	}

	// What the game answered is not asked again.
	var asked atomic.Int32
	c = serve(t, func(w http.ResponseWriter, _ *http.Request) { asked.Add(1); answer(w, 403, `{"error":"no"}`) })
	_, _, err = send(0)
	why(t, err, NotAllowed)
	if asked.Load() != 1 {
		t.Errorf("a refused request went out %d times", asked.Load())
	}
}

func mayBeDone(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Perhaps
}

// TestACommandDoesNotGoOutAgainAfterALongTime: a laptop slept between two tries, and by then the
// game has forgotten the sender's id.
func TestACommandDoesNotGoOutAgainAfterALongTime(t *testing.T) {
	for asleep, want := range map[time.Duration]int32{0: 3, again / 3: 3, again + time.Second: 1, 3 * time.Hour: 1, -time.Hour: 1} {
		var asked atomic.Int32
		c := serve(t, func(http.ResponseWriter, *http.Request) { asked.Add(1); panic(http.ErrAbortHandler) })
		now := time.Now()
		c.now = func() time.Time { defer func() { now = now.Add(asleep) }(); return now }
		_, err := c.Send(t.Context(), "/api/x", 1)
		why(t, err, NoAnswer)
		if asked.Load() != want || !mayBeDone(err) {
			t.Errorf("after %v it went out %d times and not %d, %v", asleep, asked.Load(), want, err)
		}
	}
}

func TestTheClockGoesOnWhileALaptopSleeps(t *testing.T) {
	if now := New("http://game.example", "", "test").now().String(); strings.Contains(now, "m=") {
		t.Errorf("%s holds the clock that stands still", now)
	}
}

func TestWhatCannotBeDoneIsNotCalledPerhaps(t *testing.T) {
	for status, want := range map[int]bool{400: false, 403: false, 429: false, 500: true, 503: true} {
		_, err := serve(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, status, `{"error":"no"}`) }).Send(t.Context(), "/api/x", 1)
		if err == nil || mayBeDone(err) != want {
			t.Errorf("%d: %v, may be done: %t", status, err, mayBeDone(err))
		}
	}
	c := New("http://127.0.0.1:1", key, "test")
	c.Pause = 0
	if _, err := c.Send(t.Context(), "/api/x", 1); err == nil || mayBeDone(err) {
		t.Errorf("nobody was there: %v, may be done: %t", err, mayBeDone(err))
	}
	// The first try was read, and then the server went away.
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { _ = s.Listener.Close(); panic(http.ErrAbortHandler) }))
	c = New(s.URL, key, "test")
	c.Pause = 0
	if _, err := c.Send(t.Context(), "/api/x", 1); err == nil || !mayBeDone(err) {
		t.Errorf("the first try may be done: %v", err)
	}
}

func TestACallThatIsStoppedStops(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	var asked atomic.Int32
	c := serve(t, func(http.ResponseWriter, *http.Request) { asked.Add(1); stop(); panic(http.ErrAbortHandler) })
	if _, err := c.Send(ctx, "/api/x", 1); err == nil || asked.Load() != 1 {
		t.Errorf("it went out %d times, %v", asked.Load(), err)
	}
}

func TestTheAddressOfAServer(t *testing.T) {
	for text, want := range map[string]string{
		"delivery.simgit.io":          "https://delivery.simgit.io",
		"https://Delivery.simgit.io/": "https://delivery.simgit.io",
		"http://127.0.0.1:8080":       "http://127.0.0.1:8080",
		"localhost:8080":              "https://localhost:8080",
		"":                            "",
		"ftp://x":                     "",
		"https://a:b@x":               "",
		"https://x/api":               "",
		"https://x?y=1":               "",
		"https://":                    "",
	} {
		got, err := Address(text)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q is %q, %v", text, got, err)
		}
	}
}

// TestAPatientClient waits longer, and the one it was made from does not.
func TestAPatientClient(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		answer(w, 200, `{}`)
	})
	c.http.Timeout = 20 * time.Millisecond
	if _, err := c.Patient(10*time.Second).Send(t.Context(), "/api/x", nil); err != nil {
		t.Errorf("the patient one says %v", err)
	}
	_, err := c.Get(t.Context(), "/api/x")
	why(t, err, NoAnswer)
}

// TestAWholeCity: the memory of a company has no limit, so the answer with a city may be larger and slower than any other one.
func TestAWholeCity(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, `{"state":`)
		w.(http.Flusher).Flush()
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, `"`+strings.Repeat("x", 100)+`"}`)
	})
	c.most, c.http.Timeout = 50, 50*time.Millisecond
	_, err := c.Get(t.Context(), "/api/cities/1/start")
	why(t, err, NoAnswer)
	if got, err := c.Whole().Get(t.Context(), "/api/cities/1/start"); err != nil || len(got) != 112 {
		t.Errorf("a whole city has %d bytes, %v", len(got), err)
	}
	if c.most != 50 || c.http.Timeout != 50*time.Millisecond {
		t.Error("the limits of the other answers changed")
	}
}
