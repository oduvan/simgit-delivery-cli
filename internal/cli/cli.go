// Package cli is the program delivery: it reads what a player types, asks the server and lays out
// the answer. Which commands, operations and data the game has comes from the generated table in
// internal/calls. No name of a command stands in this package.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/output"
	"github.com/oduvan/simgit-delivery-cli/internal/runner"
	"github.com/oduvan/simgit-delivery-cli/internal/settings"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// The numbers a call ends with. A program that uses the CLI reads them, so they never change.
const (
	Worked       = 0
	Broke        = 1 // the CLI itself could not do its work
	BadLine      = 2 // the line cannot be read, or names something that is not there
	Refused      = 3 // the game refused it
	NotAllowed   = 4
	NoServer     = 5   // the server could not be reached, or could not answer
	ProgramEnded = 6   // in a local run a program ended
	NoStart      = 7   // a local run could not have its starting point
	Unfit        = 8   // this CLI and the game do not fit together: one of them is too old
	Stopped      = 130 // the player pressed Ctrl-C
)

// pause stands between two tries of a command. It is a variable only for the tests.
var pause = time.Second

// DefaultServer is the game.
const DefaultServer = "https://delivery.simgit.io"

// App is the CLI with everything it touches outside itself.
type App struct {
	In       io.Reader
	Out, Err io.Writer
	Env      func(string) string
	Secret   func() (string, error) // reads a line without showing it; nil when nobody types
	Settings string                 // where the settings are kept
	Runners  string                 // the folder of the downloaded runners
	Version  string
	Environ  []string                   // what the programs of a local run get
	Browser  func(address string) error // opens a page
	Terminal func() (restore func())    // remembers how the terminal is set, or nil when there is none
}

// Paths fills in where the CLI keeps its files.
func (a *App) Paths() (err error) {
	if a.Settings, err = settings.Path(); err == nil {
		a.Runners, err = runner.Folder()
	}
	return err
}

// ended is an error that ends a call with a number of its own. A call that said everything itself
// has no sentence.
type ended struct {
	number   int
	sentence string
}

func (e *ended) Error() string { return e.sentence }

func badLine(format string, args ...any) error {
	return &ended{BadLine, fmt.Sprintf(format, args...)}
}

// call is one line that was typed.
type call struct {
	*App
	Out     *output.Checked // in the place of the one of App
	ctx     context.Context
	words   []string // what is not an option
	options options
	kept    *settings.Settings
	server  string
}

// Run does one call, and returns the number it ends with.
func (a *App) Run(ctx context.Context, args []string) int {
	words, given, err := split(args)
	c := &call{App: a, Out: output.Check(a.Out), ctx: ctx, words: words, options: given}
	if err == nil {
		err = c.do()
	}
	if lost := c.Out.Err(); err == nil && lost != nil {
		err = lost // on a full disk the answer is not there, and that is not "it worked"
	}
	if err == nil {
		return Worked
	}
	number, sentence, code := Broke, err.Error(), ""
	var end *ended
	var asked *client.Error
	switch {
	case ctx.Err() != nil:
		number, sentence = Stopped, ""
	case errors.As(err, &end):
		number = end.number
	case errors.As(err, &asked):
		number, code = map[client.Why]int{client.Wrong: BadLine, client.NotAllowed: NotAllowed, client.NoAnswer: NoServer, client.Unfit: Unfit}[asked.Why], asked.Code
		if asked.Why == client.Wrong && code != "" {
			number = Refused // the line is good, and the game says no
		}
	}
	if sentence != "" {
		c.complain(sentence, code)
	}
	return number
}

// complain says what went wrong, with the refusal code of the game when there is one. For a program it is an answer like any other. When answers cannot
// be written, it goes where a person sees it.
func (c *call) complain(sentence, code string) {
	if c.json() {
		said := map[string]string{"error": sentence}
		if code != "" {
			said["code"] = code
		}
		text, _ := json.Marshal(said)
		if c.say("%s", text); c.Out.Err() == nil {
			return
		}
	}
	c.note("delivery: %s", sentence)
}

// note says something that is no part of the answer. What a server wrote may be in it.
func (c *call) note(format string, args ...any) {
	_, _ = fmt.Fprintln(c.Err, show.Lines(fmt.Sprintf(format, args...)))
}

func (c *call) say(format string, args ...any) { _, _ = fmt.Fprintf(c.Out, format+"\n", args...) }

func (c *call) json() bool { return c.options.has("json") }

func (c *call) do() error {
	if len(c.words) == 0 || c.options.has("help") || c.words[0] == "help" {
		if len(c.words) > 0 && c.words[0] == "help" {
			c.words = c.words[1:]
		}
		return c.help()
	}
	if o, ok := own[c.words[0]]; ok {
		if err := c.allows(append([]string{"json", "server"}, o.options...)); err != nil {
			return err
		}
		c.words = c.words[1:]
		return o.do(c)
	}
	return c.typed()
}

// prepare reads the settings and finds the server of this call.
func (c *call) prepare() error {
	if c.kept != nil {
		return nil
	}
	kept, err := settings.Load(c.Settings)
	if err != nil {
		return err
	}
	server := c.options.last("server")
	if server == "" {
		server = c.Env("DELIVERY_SERVER")
	}
	if server == "" {
		server = DefaultServer
	}
	if server, err = client.Address(server); err != nil {
		return err
	}
	c.kept, c.server = kept, server
	return nil
}

// client returns a client for the server of this call, with the key that belongs to that server.
func (c *call) client() (*client.Client, error) {
	if err := c.prepare(); err != nil {
		return nil, err
	}
	key := c.kept.Servers[c.server].Key
	if env := c.Env("DELIVERY_KEY"); env != "" {
		// The key in the environment belongs to the server in the environment. Another server that
		// the line names does not get it.
		home := c.Env("DELIVERY_SERVER")
		if home == "" {
			home = DefaultServer
		}
		if home, err := client.Address(home); err == nil && home == c.server {
			key = env
		}
	}
	if key != "" && !printable(key) {
		return nil, badLine("the access key holds characters that no key has. Copy it again from Settings")
	}
	cl := client.New(c.server, key, c.agent())
	cl.Pause = pause
	return cl, nil
}

func (c *call) agent() string {
	return fmt.Sprintf("delivery-cli/%s (%s; %s)", c.Version, runtime.GOOS, runtime.GOARCH)
}

func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) < 0
}

// get asks the server for something, and reads it into a shape when there is one.
func (c *call) get(path string, into any) (json.RawMessage, error) {
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	answer, err := cl.Get(c.ctx, path)
	if err != nil {
		return nil, c.signIn(cl, err)
	}
	return answer, fits(answer, into)
}

// send sends a command or an operation.
func (c *call) send(path string, body, into any) (json.RawMessage, error) {
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	return c.sendWith(cl, path, body, into)
}

func (c *call) sendWith(cl *client.Client, path string, body, into any) (json.RawMessage, error) {
	answer, err := cl.Send(c.ctx, path, body)
	if err != nil {
		return nil, c.signIn(cl, err)
	}
	return answer, fits(answer, into)
}

// signIn adds how to sign in to the error of somebody who did not.
func (c *call) signIn(cl *client.Client, err error) error {
	var e *client.Error
	if errors.As(err, &e) && e.Why == client.NotAllowed && cl.Key == "" {
		return &ended{NotAllowed, "you are not signed in at " + c.server + ". Make an access key there in Settings, and type: delivery login"}
	}
	return err
}
