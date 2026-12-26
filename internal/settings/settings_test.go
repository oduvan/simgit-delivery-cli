package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSettingsAreKeptForEachServerAndOnlyTheirPlayerReadsThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery", "settings.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set("https://one.example", Server{Key: "dlv_one", City: "3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("https://two.example", Server{Key: "dlv_two"}); err != nil {
		t.Fatal(err)
	}
	s, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Servers["https://one.example"]; got != (Server{Key: "dlv_one", City: "3"}) {
		t.Errorf("the first server came back as %+v", got)
	}
	if err := s.Set("https://one.example", Server{}); err != nil {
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
