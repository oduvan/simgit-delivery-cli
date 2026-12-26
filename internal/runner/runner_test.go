package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

// house is a made-up server with one runner for this machine.
type house struct {
	*httptest.Server
	mu    sync.Mutex
	list  deliveryapi.Runners
	file  string
	gives http.HandlerFunc // in place of the file
	given int
	keys  []string // what came as a key with the request for the file
}

func newHouse(t *testing.T) *house {
	h := &house{}
	h.set(14, "abc123", "the runner")
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch r.URL.Path {
		case "/api/runners":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(h.list)
		case "/runners/one":
			h.given++
			h.keys = append(h.keys, r.Header.Get("Authorization"))
			if h.gives != nil {
				h.gives(w, r)
				return
			}
			_, _ = io.WriteString(w, h.file)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(h.Close)
	return h
}

// set makes the server give another runner. The list names one for another machine too.
func (h *house) set(rules int64, commit, file string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sum := sha256.Sum256([]byte(file))
	h.file = file
	h.list = deliveryapi.Runners{Rules: rules, Commit: commit, Files: []deliveryapi.RunnerFile{
		{Os: "plan9", Arch: "mips", Address: "/runners/other", Size: 5, Sha256: "00"},
		{Os: runtime.GOOS, Arch: runtime.GOARCH, Address: "/runners/one", Size: int64(len(file)), Sha256: hex.EncodeToString(sum[:])},
	}}
}

func (h *house) client() *client.Client {
	c := client.New(h.URL, "dlv_key", "test")
	c.Pause = 0
	return c
}

func get(t *testing.T, s Store, h *house) (Runner, []string, error) {
	t.Helper()
	var told []string
	r, err := s.Get(t.Context(), h.client(), func(text string) { told = append(told, text) })
	return r, told, err
}

// files are the names in the folder. After every call, nothing half finished may be there.
func files(t *testing.T, s Store) []string {
	t.Helper()
	entries, _ := os.ReadDir(s.Dir)
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), part) {
			t.Errorf("a broken download is left: %s", e.Name())
		}
		names = append(names, e.Name())
	}
	return names
}

func TestARunnerIsDownloadedOnce(t *testing.T) {
	h, s := newHouse(t), Store{filepath.Join(t.TempDir(), "deep", "runners")}
	r, told, err := get(t, s, h)
	if err != nil || r.Rules != 14 || r.Commit != "abc123" || len(told) != 1 || !strings.Contains(told[0], "rules version 14") {
		t.Fatalf("the first time: %+v, %q, %v", r, told, err)
	}
	if text, _ := os.ReadFile(r.Path); string(text) != "the runner" {
		t.Errorf("the runner holds %q", text)
	}
	if info, _ := os.Stat(r.Path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("the runner can be used by %v", info.Mode())
	}
	if h.keys[0] != "" {
		t.Error("the key goes with a download that anybody may do")
	}
	again, told, err := get(t, s, h)
	if err != nil || again.Path != r.Path || len(told) != 0 || h.given != 1 {
		t.Errorf("the second time: %+v, %q, %v, after %d downloads", again, told, err, h.given)
	}

	// Somebody changed the file. It is never started like that.
	_ = os.WriteFile(r.Path, []byte("something else"), 0o700)
	if _, _, err := get(t, s, h); err != nil || h.given != 2 {
		t.Errorf("a changed runner: %v, after %d downloads", err, h.given)
	}
	if text, _ := os.ReadFile(r.Path); string(text) != "the runner" {
		t.Errorf("a changed runner stays: %q", text)
	}

	// The same rules in another commit are another runner.
	h.set(14, "def456", "the next runner")
	if next, _, err := get(t, s, h); err != nil || next.Path == r.Path || len(files(t, s)) != 4 { // each with its sum
		t.Errorf("the next one: %+v, %v", next, err)
	}
}

func TestWhatIsKept(t *testing.T) {
	h, s := newHouse(t), Store{t.TempDir()}
	for _, commit := range []string{"one", "two", "three"} {
		h.set(14, commit, commit)
		if _, _, err := get(t, s, h); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.set(14, "one", "one") // the game went back to an older version
	if _, _, err := get(t, s, h); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"notes.txt", "runner-14-x-plan9-mips", part + "old", part + "young"} {
		_ = os.WriteFile(filepath.Join(s.Dir, other), nil, 0o600)
	}
	past := time.Now().Add(-loading)
	_ = os.Chtimes(filepath.Join(s.Dir, part+"old"), past, past)
	_ = os.Mkdir(filepath.Join(s.Dir, name(3, "folder")), 0o700)
	order := func(all []Runner, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range all {
			out = append(out, r.Commit)
		}
		return strings.Join(out, " ")
	}
	if got := order(s.List()); got != "one three two" {
		t.Errorf("the runners, the last used first: %s", got)
	}
	if got := order(s.Clean()); got != "three two" {
		t.Errorf("removed: %s", got)
	}
	if got := order(s.List()); got != "one" {
		t.Errorf("after cleaning: %s", got)
	}
	// The runner with its sum, a download that may still go on, and what is no runner of this machine.
	young := filepath.Join(s.Dir, part+"young")
	if _, err := os.Stat(young); err != nil {
		t.Errorf("cleaning broke a download of another call: %v", err)
	}
	_ = os.Remove(young)
	if got := files(t, s); len(got) != 5 {
		t.Errorf("cleaning left %q", got)
	}
	none := Store{filepath.Join(s.Dir, "nothing")}
	if a, b := order(none.List()), order(none.Clean()); a+b != "" {
		t.Errorf("a folder that is not there holds %s%s", a, b)
	}
}

func TestADownloadThatGoesWrong(t *testing.T) {
	for want, change := range map[string]func(*house){
		"broke off": func(h *house) {
			h.gives = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "10")
				_, _ = io.WriteString(w, "the")
			}
		},
		"3 bytes in place of 10":           func(h *house) { h.file = "the" },
		"11 bytes in place of 10":          func(h *house) { h.file = "the runner and more" },
		"not the one the server described": func(h *house) { h.file = "THE RUNNER" },
		"does not give the file (status 503)": func(h *house) {
			h.gives = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }
		},
		"does not give the file (status 302)": func(h *house) {
			h.gives = func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://elsewhere.example/", 302) }
		},
		"not its own":                   func(h *house) { h.list.Files[1].Address = "https://elsewhere.example/runner" },
		"no runner for this kind":       func(h *house) { h.list.Files = h.list.Files[:1] },
		"in a way that cannot be right": func(h *house) { h.list.Commit = "../../../etc/passwd" },
		"describes its runner in a way": func(h *house) { h.list.Files[1].Sha256 = "" },
	} {
		h, s := newHouse(t), Store{t.TempDir()}
		change(h)
		if r, _, err := get(t, s, h); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v, %v, want %q", r, err, want)
		}
		if left := files(t, s); len(left) != 0 {
			t.Errorf("after %q the folder holds %q", want, left)
		}
	}
}

func TestADownloadThatIsStopped(t *testing.T) {
	h, s := newHouse(t), Store{t.TempDir()}
	began := make(chan bool)
	h.gives = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "the")
		w.(http.Flusher).Flush()
		close(began)
		<-r.Context().Done()
	}
	ctx, stop := context.WithCancel(t.Context())
	go func() { <-began; stop() }()
	if _, err := s.Get(ctx, h.client(), func(string) {}); err == nil {
		t.Error("a stopped download gives a runner")
	}
	files(t, s)
}

// TestTwoCallsAtOnce starts two runs at the same moment, as an editor and a terminal may.
func TestTwoCallsAtOnce(t *testing.T) {
	h, s := newHouse(t), Store{t.TempDir()}
	var all sync.WaitGroup
	for range 6 {
		all.Add(1)
		go func() {
			defer all.Done()
			r, err := s.Get(t.Context(), h.client(), func(string) {})
			if err != nil || sum(r.Path) != h.list.Files[1].Sha256 {
				t.Errorf("%+v, %v", r, err)
			}
		}()
	}
	all.Wait()
	if left := files(t, s); len(left) != 2 {
		t.Errorf("the folder holds %q", left)
	}
}

// TestARunnerThatIsNotAsItWasDownloaded: without the server, only the sum next to it can tell.
func TestARunnerThatIsNotAsItWasDownloaded(t *testing.T) {
	h, s := newHouse(t), Store{t.TempDir()}
	r, _, err := get(t, s, h)
	if err != nil || !r.Good() {
		t.Fatalf("a fresh one: %t, %v", r.Good(), err)
	}
	_ = os.WriteFile(r.Path, []byte("the runne"), 0o700)
	if r.Good() {
		t.Error("half a file is good")
	}
	if r, _, err = get(t, s, h); err != nil || !r.Good() {
		t.Errorf("after it was downloaded again: %t, %v", r.Good(), err)
	}
	_ = os.Remove(sumFile(r.Path))
	if r.Good() {
		t.Error("one without a sum is good")
	}
	if r, _, err = get(t, s, h); err != nil || !r.Good() || h.given != 2 {
		t.Errorf("a missing sum is not written again: %t, %v, after %d downloads", r.Good(), err, h.given)
	}
	_, _ = os.Remove(r.Path), os.Remove(sumFile(r.Path))
	if r.Good() {
		t.Error("no file at all is good")
	}
}

func TestAFolderThatCannotBeWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(file, nil, 0o600)
	_, _, err := get(t, Store{filepath.Join(file, "runners")}, newHouse(t))
	if err == nil || errors.As(err, new(*client.Error)) {
		t.Errorf("a folder below a file: %v. The server has nothing to do with it", err)
	}
}
