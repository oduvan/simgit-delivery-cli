package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func to(want Server) func(*Server) { return func(s *Server) { *s = want } }

func TestSettingsAreKeptForEachServerAndOnlyTheirPlayerReadsThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery", "settings.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Change("https://one.example", to(Server{Key: "dlv_one", City: "3"})); err != nil {
		t.Fatal(err)
	}
	if err := s.Change("https://two.example", to(Server{Key: "dlv_two"})); err != nil {
		t.Fatal(err)
	}
	s, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Servers["https://one.example"]; got != (Server{Key: "dlv_one", City: "3"}) {
		t.Errorf("the first server came back as %+v", got)
	}
	if err := s.Change("https://one.example", to(Server{})); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); strings.Contains(string(text), "one") || !strings.Contains(string(text), "dlv_two") {
		t.Errorf("after the first server was forgotten the file is %s", text)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s has the rights %v, %v", p, info.Mode().Perm(), err)
			}
		}
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("%d files are there, and not one", len(left))
	}
}

func TestABrokenFileSaysSoAndNotWhatIsInIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"servers": {"x": {"key": "dlv_secret"`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), path) {
		t.Errorf("a broken file gives %v", err)
	}
}

// TestTwoCallsAtOnce: each call changes only what it is about, also when both read the file before
// either wrote it.
func TestTwoCallsAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	first, _ := Load(path)
	if err := first.Change("https://one.example", to(Server{Key: "dlv_one", City: "3"})); err != nil {
		t.Fatal(err)
	}
	choosing, _ := Load(path)
	leaving, _ := Load(path)
	if err := leaving.Change("https://one.example", func(s *Server) { s.Key = "" }); err != nil {
		t.Fatal(err)
	}
	if err := choosing.Change("https://one.example", func(s *Server) { s.City = "7" }); err != nil {
		t.Fatal(err)
	}
	now, err := Load(path)
	if got := now.Servers["https://one.example"]; err != nil || got != (Server{City: "7"}) {
		t.Errorf("a key that was forgotten is back: %+v, %v", got, err)
	}
	// A file that broke in the meantime is not written over.
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := choosing.Change("https://one.example", func(s *Server) { s.City = "8" }); err == nil {
		t.Error("a broken file is written over")
	}
}
