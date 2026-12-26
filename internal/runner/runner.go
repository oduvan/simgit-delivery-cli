// Package runner finds, downloads and keeps the runners: the program with the rules of the game
// that runs a city on this machine. Every version of the game has its own, so each is downloaded
// once and kept.
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

// Runner is one that is on this machine.
type Runner struct {
	Path   string    `json:"path"`
	Rules  int64     `json:"rules"`
	Commit string    `json:"commit"`
	Size   int64     `json:"size"`
	Used   time.Time `json:"used"` // when it was downloaded, or asked for again
}

// Store is the folder that holds them.
type Store struct{ Dir string }

// Folder is where the system keeps files that can be downloaded again.
func Folder() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "delivery", "runners"), nil
}

const (
	part = ".part-" // how the name of a download begins until it is checked
	// loading is a little longer than a download may take. What is older than that is nobody's.
	loading = 20 * time.Minute
)

// sumFile holds the SHA-256 the server said, next to the runner.
func sumFile(path string) string { return path + ".sha256" }

// Good says whether the file is still what was downloaded. Without the server, nobody else can say.
func (r Runner) Good() bool {
	want, err := os.ReadFile(sumFile(r.Path))
	return err == nil && string(want) == sum(r.Path)
}

var (
	goodCommit = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,63}$`)
	named      = regexp.MustCompile(`^runner-(\d+)-([0-9A-Za-z._-]+)-` + runtime.GOOS + `-` + runtime.GOARCH + regexp.QuoteMeta(exe()) + `$`)
)

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func name(rules int64, commit string) string {
	return fmt.Sprintf("runner-%d-%s-%s-%s%s", rules, commit, runtime.GOOS, runtime.GOARCH, exe())
}

// List is every runner for this kind of machine, the one that was used last first.
func (s Store) List() ([]Runner, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []Runner
	for _, e := range entries {
		m := named.FindStringSubmatch(e.Name())
		info, err := e.Info()
		if m == nil || err != nil || !info.Mode().IsRegular() {
			continue
		}
		rules, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			continue
		}
		found = append(found, Runner{filepath.Join(s.Dir, e.Name()), rules, m[2], info.Size(), info.ModTime()})
	}
	slices.SortFunc(found, func(a, b Runner) int { return b.Used.Compare(a.Used) })
	return found, nil
}

// Clean removes every runner but the one that was used last, and what broken downloads left. It
// returns the removed ones.
func (s Store) Clean() ([]Runner, error) {
	s.sweep()
	all, err := s.List()
	if err != nil || len(all) == 0 {
		return nil, err
	}
	for i, r := range all[1:] {
		if err := os.Remove(r.Path); err != nil {
			return all[1 : 1+i], err
		}
		_ = os.Remove(sumFile(r.Path))
	}
	return all[1:], nil
}

// sweep removes downloads that never ended. A younger one may belong to another call.
func (s Store) sweep() {
	entries, _ := os.ReadDir(s.Dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), part) && time.Since(info.ModTime()) >= loading {
			_ = os.Remove(filepath.Join(s.Dir, e.Name()))
		}
	}
}

// Get returns the runner of the server's version of the game. When it is not here yet, or is not
// what the server says it should be, it is downloaded. "tell" is called before a download.
func (s Store) Get(ctx context.Context, c *client.Client, tell func(string)) (Runner, error) {
	answer, err := c.Get(ctx, "/api/runners")
	if err != nil {
		return Runner{}, err
	}
	var all deliveryapi.Runners
	if err := json.Unmarshal(answer, &all); err != nil {
		return Runner{}, fmt.Errorf("%s answered something this version of the CLI does not know. A newer one may", c.Server)
	}
	i := slices.IndexFunc(all.Files, func(f deliveryapi.RunnerFile) bool { return f.Os == runtime.GOOS && f.Arch == runtime.GOARCH })
	if i < 0 {
		return Runner{}, fmt.Errorf("%s has no runner for this kind of machine, %s on %s", c.Server, runtime.GOOS, runtime.GOARCH)
	}
	file := all.Files[i]
	if !goodCommit.MatchString(all.Commit) || len(file.Sha256) != 2*sha256.Size || file.Size <= 0 || file.Size > 1<<30 {
		return Runner{}, fmt.Errorf("%s describes its runner in a way that cannot be right", c.Server)
	}
	r := Runner{filepath.Join(s.Dir, name(all.Rules, all.Commit)), all.Rules, all.Commit, file.Size, time.Now()}
	want := strings.ToLower(file.Sha256)
	if sum(r.Path) != want {
		tell(fmt.Sprintf("Downloading the runner, %.1f MB: rules version %d.", float64(file.Size)/1e6, all.Rules))
		if err := s.download(ctx, c, file, r.Path); err != nil {
			return Runner{}, err
		}
	}
	if kept, _ := os.ReadFile(sumFile(r.Path)); string(kept) != want {
		if err := os.WriteFile(sumFile(r.Path), []byte(want), 0o600); err != nil {
			return Runner{}, err
		}
	}
	// It is the newest from now on, also when the game went back to an older version.
	_ = os.Chtimes(r.Path, r.Used, r.Used)
	return r, nil
}

// download writes the file under a name of its own, checks it, and only then gives it the name
// under which it is started. So two calls at the same moment do not disturb each other, and a
// broken download is never started.
func (s Store) download(ctx context.Context, c *client.Client, file deliveryapi.RunnerFile, to string) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	s.sweep()
	f, err := os.CreateTemp(s.Dir, part+"*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // it is gone when all went well
	hash := sha256.New()
	err = c.Download(ctx, file.Address, file.Size, io.MultiWriter(f, hash))
	if err == nil {
		err = f.Chmod(0o700)
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != strings.ToLower(file.Sha256) {
		return errors.New("the downloaded runner is not the one the server described, so it is not used")
	}
	// When another call put the same file there first, that is as good. Another file with this name is a
	// broken one. On Windows it cannot be replaced while somebody reads it, so it may take a moment.
	err = place(f.Name(), to)
	for tries := 0; err != nil && sum(to) != strings.ToLower(file.Sha256); tries++ {
		if tries == 20 {
			return err
		}
		time.Sleep(50 * time.Millisecond)
		err = os.Rename(f.Name(), to)
	}
	return nil
}

// sum is the SHA-256 of a file, or nothing when it is not there.
func sum(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}
