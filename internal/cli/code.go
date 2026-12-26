package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
	"github.com/oduvan/simgit-delivery-cli/internal/words"
)

// programs asks how the player's uploaded programs do.
func (c *call) programs(city string) (answer []byte, all []deliveryapi.ProgramStatus, err error) {
	answer, err = c.send("/api/cities/"+city+"/operations/"+url.PathEscape(deliveryapi.OperationCodeStatus), map[string]any{}, &all)
	return answer, all, err
}

// newestErrors is how many errors of a program are shown when nobody asks for all.
const newestErrors = 3

// codeStatus says how each uploaded program does.
func (c *call) codeStatus(map[string]any) error {
	city, err := c.city()
	if err != nil {
		return err
	}
	answer, all, err := c.programs(city)
	if err != nil {
		return err
	}
	if c.json() {
		return c.put(answer)
	}
	if len(all) == 0 {
		c.say("No repository is connected to this company. Connect one on the website: %s", c.server)
	}
	for i, p := range all {
		if i > 0 {
			c.say("")
		}
		c.program(p)
	}
	return nil
}

func (c *call) program(p deliveryapi.ProgramStatus) {
	c.say("%s · %s%s", show.Clean(p.Repository), languages[p.Language], given(" · branch %s", p.Branch))
	rows := [][]string{{"Program", state(p)}}
	if p.Trouble != nil {
		rows = append(rows, []string{"Trouble", show.Clean(*p.Trouble)})
	}
	if q := p.Push; q != nil {
		rows = append(rows, []string{"Newest push", fmt.Sprintf("version %s · %s · commit %.7s", number(q.Version), pushed(*q), show.Clean(q.Commit))})
		if q.Why != nil {
			rows = append(rows, []string{"Why", place(q.File, q.Line) + show.Clean(*q.Why)})
		}
	}
	var b strings.Builder
	show.Table(&b, rows, nil, "  ")
	_, _ = fmt.Fprint(c.Out, b.String())
	if len(p.Errors) == 0 {
		return
	}
	c.say("  Errors, the newest first")
	everything := c.options.has("errors")
	for i, e := range p.Errors {
		if i == newestErrors && !everything {
			c.say("    And %s more. All of them, in full: --errors", number(int64(len(p.Errors)-i)))
			break
		}
		times := ""
		if e.Count > 1 {
			times = fmt.Sprintf(" · %s times", number(e.Count))
		}
		c.say("    tick %s · version %s%s%s", number(e.Tick), number(e.Version), given(" · while handling: %s", e.During), times)
		text := strings.TrimRight(e.Text, "\n")
		if !everything {
			c.say("      %s%s", place(e.File, e.Line), show.Clean(inShort(text)))
			continue
		}
		if where := place(e.File, e.Line); where != "" {
			c.say("      %s", strings.TrimSuffix(where, ": "))
		}
		c.lines("      ", text)
		if len(e.Before) > 0 {
			c.say("      printed just before:")
			c.lines("        ", strings.Join(e.Before, "\n"))
		}
	}
}

// inShort is what went wrong, in one line. Python prints it last, after the calls that led there. Go prints it first.
func inShort(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	if strings.HasPrefix(first, "panic: ") || strings.HasPrefix(first, "fatal error: ") {
		return first
	}
	return text[strings.LastIndexByte(text, '\n')+1:]
}

func (c *call) lines(indent, text string) {
	for _, line := range strings.Split(show.Lines(text), "\n") {
		c.say("%s", strings.TrimRight(indent+line, " "))
	}
}

var languages = map[string]string{"python": "Python", "go": "Go"}

// given puts a text that may be missing into a sentence, or gives nothing.
func given(format string, text *string) string {
	if text == nil {
		return ""
	}
	return fmt.Sprintf(format, show.Clean(*text))
}

// place is where in the code something is.
func place(file *string, line *int64) string {
	if file == nil {
		return ""
	}
	if line == nil {
		return show.Clean(*file) + ": "
	}
	return fmt.Sprintf("%s, line %s: ", show.Clean(*file), number(*line))
}

func pushed(p deliveryapi.Push) string {
	if p.State == "empty" {
		return "there is no program in it"
	}
	return show.Clean(p.State)
}

// state is how a program does, as a sentence.
func state(p deliveryapi.ProgramStatus) string {
	version, tick := "", func(n *int64) string {
		if n == nil {
			return "a later tick"
		}
		return "tick " + number(*n)
	}
	if p.Version != nil {
		version = "version " + number(*p.Version)
	}
	switch p.State {
	case "empty":
		return "none yet · push a start file, and it runs"
	case "waiting":
		if p.Away {
			return version + " waits · the server cannot start programs just now, which is no fault of your code; it starts as soon as the server can"
		}
		if p.NoRoom {
			return version + " waits · too many programs run on the server, and it starts as soon as there is a place"
		}
		return version + " waits · it starts in a moment, or when its city wakes up"
	case "running":
		return fmt.Sprintf("%s runs since %s · %s", version, tick(p.Since), errorsOf(p))
	case "crashed":
		return fmt.Sprintf("%s stopped by itself · it starts again at %s", version, tick(p.NextStart))
	case "broken":
		again := "it starts again just now"
		if p.NextStart != nil {
			again = "it starts again at " + tick(p.NextStart)
		}
		return fmt.Sprintf("%s keeps crashing: %s times in a row since %s · %s", version, number(p.Crashes), tick(p.FirstCrash), again)
	}
	return strings.TrimSpace(show.Clean(p.State) + " " + version) // from a newer server
}

func errorsOf(p deliveryapi.ProgramStatus) string {
	switch p.ErrorsSince {
	case 0:
		return "no error since then"
	case 1:
		return "1 error since then"
	}
	return number(p.ErrorsSince) + " errors since then"
}

// ---------------------------------------------------------------- the check of code

// checking is how long to wait for the check of code. The server gives a check one minute, and only a few run
// at once.
const checking = 3 * time.Minute

// codeCheck asks whether the code in a folder would be accepted.
func (c *call) codeCheck(params map[string]any) error {
	city, err := c.city()
	if err != nil {
		return err
	}
	var a deliveryapi.CodeCheck
	cl, err := c.client()
	if err != nil {
		return err
	}
	answer, err := c.sendWith(cl.Patient(checking), "/api/cities/"+city+"/operations/"+url.PathEscape(deliveryapi.OperationCheckCode), params, &a)
	if err != nil {
		return err
	}
	switch {
	case c.json():
		c.say("%s", oneLine(answer))
	case a.Accepted:
		c.say("accepted: a push of this code would run")
	case a.Why == nil:
		c.say("it would be refused: %s", words.Because(nil))
	default:
		c.say("it would be refused: %s%s", place(a.File, a.Line), show.Clean(*a.Why))
	}
	if !a.Accepted {
		return &ended{Refused, ""}
	}
	return nil
}

// mostCode is how much code the game takes in one request.
const mostCode = 1 << 20

// isCodeFile says whether a file is code of a program in Python or in Go. The tests of a Go program are
// no part of it.
func isCodeFile(name string) bool {
	switch filepath.Ext(name) {
	case ".py", ".s": // Go code may have functions in assembly
		return true
	case ".go":
		return !strings.HasSuffix(name, "_test.go")
	}
	return name == "go.mod"
}

// embedding is one pattern in a line of //go:embed. In quotes it can have a space.
var embedding = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|`[^`]*`|\\S+")

// embeds finds the files that Go code puts into its program: the lines //go:embed name its patterns.
// Without these files the program does not build. The name of the file has the folders in front.
func embeds(name, text string) (patterns []string) {
	if filepath.Ext(name) != ".go" {
		return nil
	}
	for line := range strings.Lines(text) {
		named, ok := strings.CutPrefix(line, "//go:embed ")
		if !ok {
			continue
		}
		for _, pattern := range embedding.FindAllString(named, -1) {
			if plain, err := strconv.Unquote(pattern); err == nil {
				pattern = plain
			}
			patterns = append(patterns, path.Join(path.Dir(name), strings.TrimPrefix(pattern, "all:")))
		}
	}
	return patterns
}

// embedded says whether a file, or a folder above it, is what one of the patterns names.
func embedded(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		for at := name; at != "."; at = path.Dir(at) {
			if ok, _ := path.Match(pattern, at); ok {
				return true
			}
		}
		return false
	})
}

// readCode reads the code files of a folder, or one file in Python. No Go code builds without the rest of its
// package, so for a file in Go it reads the whole folder. Hidden folders, Python environments,
// node_modules and vendor are left out, because they are no part of a program. What Go code embeds is
// sent with it.
func readCode(from string) ([]deliveryapi.CodeFile, error) {
	at, err := os.Stat(from)
	if err != nil {
		return nil, badLine("%q cannot be read: %v", from, why(err))
	}
	files, size := []deliveryapi.CodeFile{}, 0
	add := func(at, name string) error {
		text, err := os.ReadFile(at)
		if err != nil {
			return badLine("%q cannot be read: %v", at, why(err))
		}
		if !utf8.Valid(text) {
			return badLine("%q is not UTF-8 text, so it cannot be sent to be checked", at)
		}
		if size += len(text); size > mostCode {
			return badLine("the code in %q is larger than 1 MB, and the game checks no more at once. Name the folder of your program", from)
		}
		files = append(files, deliveryapi.CodeFile{Name: name, Text: string(text)})
		return nil
	}
	var patterns, others []string
	if !at.IsDir() {
		if filepath.Ext(from) == ".go" {
			return readCode(filepath.Dir(from))
		}
		if at.Size() > mostCode {
			return nil, badLine("%q is larger than 1 MB, and the game checks no more at once", from)
		}
		return files, add(from, filepath.Base(from))
	}
	err = filepath.WalkDir(from, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return badLine("%q cannot be read: %v", at, why(err))
		}
		if d.IsDir() {
			if at != from && noCode(at, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		name, err := filepath.Rel(from, at)
		if err != nil {
			return err
		}
		if name = filepath.ToSlash(name); !isCodeFile(d.Name()) {
			others = append(others, name)
			return nil
		}
		if err := add(at, name); err != nil {
			return err
		}
		patterns = append(patterns, embeds(name, files[len(files)-1].Text)...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, name := range others {
		if embedded(patterns, name) {
			if err := add(filepath.Join(from, filepath.FromSlash(name)), name); err != nil {
				return nil, err
			}
		}
	}
	if len(files) == 0 {
		return nil, badLine("there is no code in %q", from)
	}
	return files, nil
}

func noCode(path, name string) bool {
	if strings.HasPrefix(name, ".") || slices.Contains([]string{"node_modules", "__pycache__", "vendor"}, name) {
		return true
	}
	_, err := os.Lstat(filepath.Join(path, "pyvenv.cfg")) // it marks a Python environment
	return err == nil
}

// why is an error of the system without the path, which the sentence names already.
func why(err error) error {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	return err
}

// isCode says whether a parameter is the code in a folder.
func isCode(p calls.Param) bool { return p.Kind == "files" }
