package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests run the two scripts that install delivery, against a made-up server. install.sh runs in the sh
// of the machine, and install.ps1 in every PowerShell that is there. The game's own repository installs the
// real CLI from the real server with the line that players type.

// shop is a made-up server that gives out the CLI. A test changes it while it runs, with set.
type shop struct {
	*httptest.Server
	busy   sync.Mutex
	files  map[string]string
	sums   map[string]string // in place of the right ones
	breaks string            // the file whose download breaks off
	older  bool              // it does not give out the CLI yet
}

func newShop(t *testing.T) *shop {
	s := &shop{files: map[string]string{}, sums: map[string]string{}}
	for _, os := range []string{"linux", "darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			name := "delivery-" + os + "-" + arch
			if os == "windows" {
				name += ".exe"
			}
			s.files[name] = program("new for " + os + "/" + arch)
		}
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.busy.Lock()
		defer s.busy.Unlock()
		name := strings.TrimPrefix(r.URL.Path, "/cli/")
		text, there := s.files[name]
		w.Header().Set("Content-Type", "application/octet-stream")
		switch {
		case s.older:
			http.NotFound(w, r)
		case name == "sha256sums":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			for _, name := range slices.Sorted(maps.Keys(s.files)) {
				sum := fmt.Sprintf("%x", sha256.Sum256([]byte(s.files[name])))
				if s.sums[name] != "" {
					sum = s.sums[name]
				}
				_, _ = fmt.Fprintf(w, "%s  %s\n", sum, name)
			}
		case !there:
			http.NotFound(w, r)
		case name == s.breaks:
			w.Header().Set("Content-Length", strconv.Itoa(len(text)))
			_, _ = w.Write([]byte(text[:len(text)/2]))
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		default:
			_, _ = w.Write([]byte(text))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// set changes what the server does, while it answers nobody.
func (s *shop) set(do func()) {
	s.busy.Lock()
	defer s.busy.Unlock()
	do()
}

// program is what is given out: a script that says which one it is. It is as large as half a megabyte.
func program(name string) string {
	return "#!/bin/sh\n# simgit-delivery-cli\n[ \"$1\" = version ] || exit 9\necho 'delivery " + name + "'\nexit 0\n" + strings.Repeat("#\n", 1<<18)
}

// machine is one with a home, and with only the tools that a test names.
type machine struct {
	t      *testing.T
	home   string
	tools  string
	env    map[string]string
	limits string // what is typed before the script starts
}

func newMachine(t *testing.T, s *shop, tools ...string) *machine {
	t.Helper()
	m := &machine{t: t, home: t.TempDir(), tools: t.TempDir()}
	m.env = map[string]string{"HOME": m.home, "PATH": m.tools, "SHELL": "/bin/zsh", "DELIVERY_SERVER": s.URL}
	m.has("sh", "uname", "mkdir", "mktemp", "mv", "rm", "chmod", "sed", "grep")
	m.has(tools...)
	return m
}

func (m *machine) has(tools ...string) {
	m.t.Helper()
	for _, name := range tools {
		at, err := exec.LookPath(name)
		if err != nil {
			m.t.Skipf("there is no %s here", name)
		}
		if err := os.Symlink(at, filepath.Join(m.tools, name)); err != nil {
			m.t.Fatal(err)
		}
	}
}

// says puts a tool there that prints something.
func (m *machine) says(tool, script string) {
	m.t.Helper()
	at := filepath.Join(m.tools, tool)
	_ = os.Remove(at)
	if err := os.WriteFile(at, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) runs(cmd *exec.Cmd) (string, error) {
	m.t.Helper()
	cmd.Dir = m.home
	for name, value := range m.env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if ended := (*exec.ExitError)(nil); err != nil && !errors.As(err, &ended) {
		m.t.Fatal(err)
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n"), err // a line of Windows ends with both
}

// installs pipes the script into sh, as the line that players type does.
func (m *machine) installs(script string) (string, error) {
	m.t.Helper()
	ctx, stop := context.WithTimeout(m.t.Context(), time.Minute)
	defer stop()
	cmd := exec.CommandContext(ctx, "sh", "-c", m.limits+"exec sh")
	cmd.Stdin = strings.NewReader(script)
	return m.runs(cmd)
}

// left lists the files in the home, and what the installed program says.
func (m *machine) left(program string) (files []string, says string) {
	m.t.Helper()
	if err := filepath.WalkDir(m.home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() || strings.HasPrefix(d.Name(), ".delivery") || strings.HasPrefix(d.Name(), "new-") {
			name, _ := filepath.Rel(m.home, path)
			files = append(files, filepath.ToSlash(name))
		}
		return err
	}); err != nil {
		m.t.Fatal(err)
	}
	text, _ := os.ReadFile(filepath.Join(m.home, program)) // it is not always there
	_, says, _ = strings.Cut(string(text), "echo 'delivery ")
	says, _, _ = strings.Cut(says, "'")
	return files, says
}

func (m *machine) old(program string) {
	m.t.Helper()
	at := filepath.Join(m.home, program)
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte("#!/bin/sh\n# simgit-delivery-cli\necho 'delivery old'\n"), 0o755)); err != nil {
		m.t.Fatal(err)
	}
}

const here = ".local/bin/delivery"

func script(t *testing.T, name string) string {
	t.Helper()
	if name == "install.sh" && runtime.GOOS == "windows" {
		t.Skip("on Windows it is install.ps1")
	}
	text, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if i := bytes.IndexFunc(text, func(r rune) bool { return r > 126 }); i >= 0 {
		t.Errorf("%s has a letter that an old PowerShell reads wrongly: %q", name, text[max(0, i-20):i+4])
	}
	return string(text)
}

// kind is this machine, as the names of the files say it.
var kind = runtime.GOOS + "/" + runtime.GOARCH

func TestInstalling(t *testing.T) {
	text := script(t, "install.sh")
	for _, tools := range [][]string{{"curl", "sha256sum"}, {"wget", "sha256sum"}, {"curl", "shasum", "perl"}, {"curl", "openssl"}, {"wget", "openssl"}} {
		t.Run(strings.Join(tools, " and "), func(t *testing.T) {
			m := newMachine(t, newShop(t), tools...)
			for _, before := range []string{"", "old"} {
				if before != "" {
					m.old(here)
				}
				out, err := m.installs(text)
				files, says := m.left(here)
				if err != nil || !slices.Equal(files, []string{here}) || says != "new for "+kind {
					t.Errorf("there are %v, and it says %q: %v\n%s", files, says, err, out)
				}
				if info, err := os.Stat(filepath.Join(m.home, here)); err != nil || info.Mode().Perm() != 0o755 {
					t.Errorf("it is %v, %v", info, err)
				}
				if !strings.Contains(out, "Installed as "+m.home+"/"+here+"\n") || !strings.HasSuffix(out, "and type: delivery login --server "+m.env["DELIVERY_SERVER"]+"\n") {
					t.Errorf("it says\n%s", out)
				}
			}
		})
	}
}

// fetching are tools that every machine has, in one way or another.
func fetching(t *testing.T) []string {
	t.Helper()
	var tools []string
	for _, some := range [][]string{{"curl", "wget"}, {"sha256sum", "openssl"}} {
		i := slices.IndexFunc(some, func(name string) bool { _, err := exec.LookPath(name); return err == nil })
		if i < 0 {
			t.Skipf("there is none of %v here", some)
		}
		tools = append(tools, some[i])
	}
	return tools
}

// TestAnInstallThatGoesWrong leaves the program that was there, and nothing of its own.
func TestAnInstallThatGoesWrong(t *testing.T) {
	text := script(t, "install.sh")
	file := "delivery-" + strings.Replace(kind, "/", "-", 1)
	for what, c := range map[string]struct {
		do   func(m *machine, s *shop)
		want string
	}{
		"another file than the server has": {func(_ *machine, s *shop) { s.sums[file] = strings.Repeat("0", 64) }, "what arrived is not what the server has"},
		"the download breaks off":          {func(_ *machine, s *shop) { s.breaks = file }, "delivery was not installed: "},
		"the disk is full":                 {func(m *machine, _ *shop) { m.limits = "ulimit -f 100; " }, "delivery was not installed: "},
		"the server is away":               {func(_ *machine, s *shop) { s.Close() }, "did not work"},
		"the server has none":              {func(_ *machine, s *shop) { clear(s.files) }, "has no delivery for " + kind},
		"a server from before the CLI":     {func(_ *machine, s *shop) { s.older = true }, "did not work"},
		"another processor":                {func(m *machine, _ *shop) { m.says("uname", `[ "$1" = -s ] && echo Linux || echo riscv64`) }, "for a processor of the kind riscv64"},
		"another system":                   {func(m *machine, _ *shop) { m.says("uname", "echo Haiku") }, "there is no delivery for Haiku"},
		"a shell on Windows":               {func(m *machine, _ *shop) { m.says("uname", "echo MINGW64_NT-10.0") }, "type this line in PowerShell: irm http"},
		"no curl and no wget":              {func(m *machine, _ *shop) { m.lacks("curl", "wget") }, "it needs curl or wget"},
		"nothing to check with":            {func(m *machine, _ *shop) { m.lacks("sha256sum", "openssl") }, "it needs sha256sum, shasum or openssl"},
		"no https in front":                {func(m *machine, s *shop) { m.env["DELIVERY_SERVER"] = strings.TrimPrefix(s.URL, "http://") }, "the download from https://127.0.0.1:"},
		"a program that does not start":    {func(_ *machine, s *shop) { s.files[file] = "#!/bin/sh\nexit 1\n" }, "does not start on this machine"},
		"Ctrl-C":                           {func(m *machine, _ *shop) { m.says("chmod", `kill -INT $PPID; sleep 1; /bin/chmod "$@"`) }, ""},
	} {
		t.Run(what, func(t *testing.T) {
			s := newShop(t)
			m := newMachine(t, s, append(fetching(t), "sleep")...)
			m.old(here)
			s.set(func() { c.do(m, s) })
			out, err := m.installs(text)
			if files, says := m.left(here); err == nil || !strings.Contains(out, c.want) || !slices.Equal(files, []string{here}) || says != "old" {
				t.Errorf("it ends with %v, there are %v, and the program says %q\n%s", err, files, says, out)
			}
		})
	}
	t.Run("a folder in its place", func(t *testing.T) {
		m := newMachine(t, newShop(t), fetching(t)...)
		if err := os.MkdirAll(filepath.Join(m.home, here), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := m.installs(text); err == nil || !strings.Contains(out, "is a folder") {
			t.Errorf("it ends with %v\n%s", err, out)
		}
	})
	t.Run("another program with its name", func(t *testing.T) {
		m := newMachine(t, newShop(t), fetching(t)...)
		m.old(here)
		if err := os.WriteFile(filepath.Join(m.home, here), []byte("#!/bin/sh\necho 'delivery of pizza'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := m.installs(text)
		if files, says := m.left(here); err == nil || !strings.Contains(out, "is another program, and it stays") || !slices.Equal(files, []string{here}) || says != "of pizza" {
			t.Errorf("it ends with %v, there are %v, and the program says %q\n%s", err, files, says, out)
		}
	})
	t.Run("on a new Mac, a terminal for the older ones", func(t *testing.T) {
		m := newMachine(t, newShop(t), fetching(t)...)
		m.says("uname", `[ "$1" = -s ] && echo Darwin || echo x86_64`)
		m.says("sysctl", `[ "$*" = "-n hw.optional.arm64" ] && echo 1`)
		m.env["DELIVERY_SERVER"] += "/" // the address as a browser shows it
		out, err := m.installs(text)
		if _, says := m.left(here); err != nil || says != "new for darwin/arm64" || strings.Contains(out, "/\n") {
			t.Errorf("it ends with %v, and the program says %q\n%s", err, says, out)
		}
	})
	t.Run("a folder that is not the player's", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root may write everywhere")
		}
		m := newMachine(t, newShop(t), fetching(t)...)
		m.env["DELIVERY_BIN"] = "/usr/bin"
		if out, err := m.installs(text); err == nil || !strings.Contains(out, "nothing can be written into /usr/bin") {
			t.Errorf("it ends with %v\n%s", err, out)
		}
	})
}

func (m *machine) lacks(tools ...string) {
	for _, name := range tools {
		_ = os.Remove(filepath.Join(m.tools, name))
	}
}

// TestAPartOfTheScript: when the line breaks while the script itself is coming, nothing happens.
func TestAPartOfTheScript(t *testing.T) {
	text := script(t, "install.sh")
	for end := 0; end < len(strings.TrimSpace(text)); end += 211 {
		m := newMachine(t, newShop(t), fetching(t)...)
		m.old(here)
		if out, _ := m.installs(text[:end]); strings.Contains(out, "Downloading") {
			t.Errorf("the first %d letters do something:\n%s", end, out)
		}
		if files, says := m.left(here); len(files) != 1 || says != "old" {
			t.Errorf("after the first %d letters there are %v", end, files)
		}
	}
}

// TestWhereTheTerminalLooks: the script says what to type when the terminal does not find the program, and the line works.
func TestWhereTheTerminalLooks(t *testing.T) {
	text := script(t, "install.sh")
	for _, c := range []struct{ system, shell, there, file string }{
		{"Linux", "/bin/zsh", "", ".zshrc"}, {"Darwin", "/bin/zsh", "", ".zshrc"},
		{"Linux", "/usr/bin/bash", ".bash_profile", ".bashrc"},
		// On a Mac, bash reads only the first one that is there.
		{"Darwin", "/bin/bash", "", ".bash_profile"}, {"Darwin", "/bin/bash", ".profile", ".profile"},
		{"Darwin", "/bin/bash", ".profile .bash_login", ".bash_login"}, {"Darwin", "/bin/bash", ".bash_profile .profile", ".bash_profile"},
		{"Linux", "/bin/dash", "", ".profile"}, {"Linux", "", "", ".profile"}, {"Darwin", "not set", "", ".profile"},
	} {
		shell, file := c.shell, c.file
		m := newMachine(t, newShop(t), fetching(t)...)
		m.says("uname", `[ "$1" = -s ] && echo `+c.system+` || echo x86_64`)
		for _, name := range strings.Fields(c.there) {
			if err := os.WriteFile(filepath.Join(m.home, name), []byte("KEPT=yes\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		m.env["SHELL"], m.env["DELIVERY_BIN"] = shell, m.home+"/my $HOME `tools' \"and\" more"
		if shell == "not set" {
			// So it is in a plain container. A bash sets it by itself, and a dash does not.
			delete(m.env, "SHELL")
			if at, err := exec.LookPath("dash"); err == nil {
				m.lacks("sh")
				if err := os.Symlink(at, filepath.Join(m.tools, "sh")); err != nil {
					t.Fatal(err)
				}
			}
		}
		out, err := m.installs(text)
		_, line, there := strings.Cut(out, "open a new terminal:\n  ")
		line, _, _ = strings.Cut(line, "\n")
		if err != nil || !there {
			t.Fatalf("%s: %v\n%s", shell, err, out)
		}
		if shell == "not set" && !strings.HasSuffix(line, "/.profile") {
			t.Logf("this sh found out by itself which shell the player has")
			_, file, _ = strings.Cut(line, ">> ~/")
		}
		out, err = m.runs(exec.Command("sh", "-c", line+"; . ~/"+file+"; delivery version"))
		if want := "delivery new for " + strings.ToLower(c.system) + "/amd64\n"; err != nil && !strings.Contains(out, want) || !strings.HasSuffix(out, want) {
			t.Errorf("%+v: after %s it says %q, %v", c, line, out, err)
		}
		for _, name := range strings.Fields(c.there) {
			if text, err := os.ReadFile(filepath.Join(m.home, name)); err != nil || !strings.HasPrefix(string(text), "KEPT=yes\n") {
				t.Errorf("%+v: %s holds %q, %v", c, name, text, err)
			}
		}
	}
	m := newMachine(t, newShop(t), fetching(t)...)
	m.env["DELIVERY_BIN"], m.env["CDPATH"] = "tools", m.home+":/" // seen from where the line is typed
	if out, err := m.installs(text); err != nil || !strings.Contains(out, m.home+"/tools:$PATH") {
		t.Errorf("for a folder without its beginning it says %v\n%s", err, out)
	}
	m.env["SHELL"], m.env["DELIVERY_BIN"] = "/usr/bin/fish", m.home+`/it's a \ tool`
	if out, _ := m.installs(text); !strings.Contains(out, "  fish_add_path '"+m.home+`/it\'s a \\ tool'`+"\n") {
		t.Errorf("for fish and a strange folder it says\n%s", out)
	}
	delete(m.env, "DELIVERY_BIN")
	if out, _ := m.installs(text); !strings.Contains(out, "  fish_add_path '"+m.home+"/.local/bin'\n") {
		t.Errorf("for fish it says\n%s", out)
	}
	m.env["PATH"] = m.home + "/.local/bin:" + m.tools
	if out, err := m.installs(text); err != nil || strings.Contains(out, "terminal") {
		t.Errorf("when the terminal finds it, it says %v\n%s", err, out)
	}
	m.env["PATH"] = m.tools + ":" + m.home + "/.local/bin"
	m.says("delivery", "echo another one")
	if out, err := m.installs(text); err != nil || !strings.Contains(out, "finds another program with this name first: "+m.tools+"/delivery\n") {
		t.Errorf("when the terminal finds another one, it says %v\n%s", err, out)
	}
}

// thisMachine has everything that this machine has. PowerShell does not start without it.
func thisMachine(t *testing.T) *machine {
	// PowerShell shows the real name of a folder. That of the temporary one is often a link, or a short name.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, home: home, env: map[string]string{}}
	for _, one := range os.Environ() {
		name, value, _ := strings.Cut(one, "=")
		m.env[name] = value
	}
	return m
}

// TestInstallingInPowerShell runs in each PowerShell of this machine: the one that comes with Windows, and the new one.
func TestInstallingInPowerShell(t *testing.T) {
	text := script(t, "install.ps1")
	const program = "delivery.exe"
	file := "delivery-windows-" + runtime.GOARCH + ".exe"
	for _, shell := range []string{"powershell", "pwsh"} {
		at, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		t.Run(shell+" refuses it wherever it is cut off", func(t *testing.T) {
			m := thisMachine(t)
			if err := os.WriteFile(filepath.Join(m.home, "come.txt"), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := m.runs(exec.Command(at, "-NoProfile", "-NonInteractive", "-Command", `
				$text = (Get-Content -Raw come.txt).Trim()
				$taken = @()
				for ($at = $text.IndexOf("& {") + 3; $at -le $text.Length; $at++) {
					$words = $null; $wrong = $null
					$null = [Management.Automation.Language.Parser]::ParseInput($text.Substring(0, $at), [ref]$words, [ref]$wrong)
					if ($wrong.Count -eq 0) { $taken += $text.Length - $at }
				}
				"taken with these numbers of letters missing: $taken."`))
			if err != nil || !strings.Contains(out, "missing: 0.") {
				t.Errorf("%v\n%s", err, out)
			}
		})
		t.Run(shell+", something else in its place", func(t *testing.T) {
			m := thisMachine(t)
			m.env["DELIVERY_SERVER"] = newShop(t).URL
			if err := errors.Join(os.WriteFile(filepath.Join(m.home, "come.txt"), []byte(text), 0o600), os.MkdirAll(filepath.Join(m.home, "tools", program), 0o755)); err != nil {
				t.Fatal(err)
			}
			wrong := map[string]string{filepath.Join(m.home, "tools"): "is a folder", filepath.Join(m.home, "come.txt"): "is a file, and not a folder"}
			if runtime.GOOS != "windows" && os.Geteuid() != 0 { // who may write everywhere there
				wrong["/usr/delivery"] = "the folder /usr/delivery cannot be made: "
			}
			other := filepath.Join("pizza", program)
			if err := errors.Join(os.Mkdir(filepath.Join(m.home, "pizza"), 0o755), os.WriteFile(filepath.Join(m.home, other), []byte("pizza"), 0o600)); err != nil {
				t.Fatal(err)
			}
			wrong[filepath.Join(m.home, "pizza")] = "is another program, and it stays"
			for folder, want := range wrong {
				m.env["DELIVERY_BIN"] = folder
				out, err := m.runs(exec.Command(at, "-NoProfile", "-NonInteractive", "-Command", "Get-Content -Raw come.txt | iex"))
				if files, _ := m.left(""); err == nil || !strings.Contains(out, want) || strings.Contains(out, "Downloading") || !slices.Equal(files, []string{"come.txt", filepath.ToSlash(other)}) || strings.Contains(out, "null") {
					t.Errorf("%s: it ends with %v, and there are %v\n%s", folder, err, files, out)
				}
			}
		})
		for what, c := range map[string]struct {
			do    func(s *shop)
			wrong string // or it installs
		}{
			"all is well":             {func(*shop) {}, ""},
			"all is well from here":   {func(*shop) {}, ""},
			"another file":            {func(s *shop) { s.sums[file] = strings.Repeat("0", 64) }, "what arrived is not what the server has"},
			"the download breaks off": {func(s *shop) { s.breaks = file }, "delivery was not installed"},
			"the server is away":      {func(s *shop) { s.Close() }, "did not work"},
			"no https in front":       {func(*shop) {}, "the download from https://127.0.0.1:"},
			"the server has none":     {func(s *shop) { clear(s.files) }, "has no delivery for windows/" + runtime.GOARCH},
			"a server without a CLI":  {func(s *shop) { s.older = true }, "did not work"},
			"only a part of it came":  {func(*shop) {}, "missing"},
		} {
			t.Run(shell+", "+what, func(t *testing.T) {
				s := newShop(t)
				m := thisMachine(t)
				folder := filepath.Join(m.home, "my tools", "it's $HOME")
				m.env["DELIVERY_SERVER"], m.env["DELIVERY_BIN"] = s.URL, folder
				if strings.HasSuffix(what, "from here") {
					m.env["DELIVERY_BIN"] = "my tools/it's $HOME"
					m.env["DELIVERY_SERVER"] += "/" // the address as a browser shows it
				}
				if strings.HasPrefix(what, "no https") {
					m.env["DELIVERY_SERVER"] = strings.TrimPrefix(s.URL, "http://")
				}
				line := text
				if strings.HasPrefix(what, "only a part") {
					line = text[:len(text)*9/10]
				}
				if err := os.WriteFile(filepath.Join(m.home, "come.txt"), []byte(line), 0o600); err != nil {
					t.Fatal(err)
				}
				s.set(func() { c.do(s) })
				for _, before := range []string{"", "old"} {
					if before != "" {
						m.old("my tools/it's $HOME/" + program)
					}
					out, err := m.runs(exec.Command(at, "-NoProfile", "-NonInteractive", "-Command", "Get-Content -Raw come.txt | iex"))
					files, says := m.left("my tools/it's $HOME/" + program)
					flat := strings.Join(strings.Fields(out), " ") // an error is broken into lines
					want := []string{"come.txt", "my tools/it's $HOME/" + program}
					if c.wrong == "" {
						if err != nil || !slices.Equal(files, want) || says != "new for windows/"+runtime.GOARCH || !strings.Contains(out, "Installed as ") || !strings.Contains(out, ";"+strings.ReplaceAll(folder, "'", "''")+"', 'User')") || !strings.Contains(out, "delivery login --server "+s.URL+"\n") {
							t.Errorf("there are %v, and it says %q: %v\n%s", files, says, err, out)
						}
					} else if err == nil || !strings.Contains(flat, c.wrong) || says != before || len(files) != len(want)-map[bool]int{true: 1}[before == ""] {
						t.Errorf("it ends with %v, there are %v, and the program says %q\n%s", err, files, says, out)
					}
				}
			})
		}
	}
}
