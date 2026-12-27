package cli

import (
	"slices"
	"strings"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

const everywhere = `Every call takes:
  --city <city>      another city than the one you chose, by its name or its id
  --server <address> another server than the game's
  --json             the answer as data, one line of JSON
  --                 what comes after it is a value, also when it begins with --

A call ends with a number: 0 it worked, 1 the CLI broke, 2 the line cannot be read, 3 the game
refused it, 4 you are not allowed to, 5 the server could not be reached, 6 in a local run a program
ended, 7 a local run could not have its starting point, 8 the CLI and the game do not fit together
because one of them is too old, 130 you stopped it with Ctrl-C.

Instead of signing in, a program can set DELIVERY_KEY, DELIVERY_CITY and DELIVERY_SERVER.
`

const folderText = "The folder with the code, or one file."

// helped is the help about one call, as data.
type helped struct {
	Usage   string       `json:"usage"`
	Text    string       `json:"text"`
	Params  []helpedPart `json:"params,omitempty"`
	Options []helpedPart `json:"options,omitempty"`
}

type helpedPart struct {
	Name     string   `json:"name"`
	Text     string   `json:"text"`
	Optional bool     `json:"optional,omitempty"`
	Values   []string `json:"values,omitempty"`
}

func parts(rows [][]string) []helpedPart {
	all := make([]helpedPart, len(rows))
	for i, row := range rows {
		all[i] = helpedPart{Name: row[0], Text: row[1]}
	}
	return all
}

// helpAsData is the same help for a program.
func (c *call) helpAsData() error {
	var out struct {
		Calls []helped     `json:"calls"`
		Data  []helpedPart `json:"data,omitempty"`
	}
	for _, name := range ownNames {
		if o := own[name]; len(c.words) == 0 || c.words[0] == name {
			h := helped{Usage: o.usage, Text: o.text}
			if name == "run" {
				h.Options = parts(runHelp())
			}
			if name == "show" {
				out.Data = parts(dataLines())
			}
			out.Calls = append(out.Calls, h)
		}
	}
	found := table()
	if len(c.words) > 0 {
		found = nil
		if _, ok := own[c.words[0]]; !ok {
			found = matching(c.words)
		}
	}
	for _, t := range found {
		h := helped{Usage: Usage(t), Text: strings.TrimSpace(t.Text + " " + special[t.Name].more)}
		for _, p := range t.Params {
			if isCode(p) {
				h.Params = append(h.Params, helpedPart{Name: "folder", Text: folderText, Optional: true})
				continue
			}
			h.Params = append(h.Params, helpedPart{p.Name, p.Text, p.Optional, p.Values})
		}
		out.Calls = append(out.Calls, h)
	}
	if len(out.Calls) == 0 {
		return c.noSuchCall()
	}
	return c.asJSON(out)
}

func (c *call) noSuchCall() error {
	return badLine("there is no call %q. All of them: delivery help", strings.Join(c.words, " "))
}

// ownNames are the calls of the CLI's own in the order in which a player meets them.
var ownNames = []string{"login", "logout", "use", "status", "show", "run", "runner", "version"}

// help writes how every call is typed, or everything about the calls that begin with some words.
func (c *call) help() error {
	if c.json() {
		return c.helpAsData()
	}
	if len(c.words) == 0 {
		c.say("delivery is the CLI of the game Delivery.\n")
		var rows [][]string
		for _, name := range ownNames {
			rows = append(rows, []string{own[name].usage, own[name].text})
		}
		c.section("", rows)
		commands, other := lines(table()[:len(calls.Commands)]), lines(table()[len(calls.Commands):])
		c.section("Commands: they change the city. Each takes --reason <text>.", commands)
		c.section("Everything else:", append(other, []string{"delivery memory list", "All values of the company's memory."}))
		c.section("Data for delivery show:", dataLines())
		c.say("%s\nMore about one call: delivery help <call>", everywhere)
		return nil
	}
	if o, ok := own[c.words[0]]; ok {
		c.say("%s\n\n%s", o.usage, o.text)
		switch c.words[0] {
		case "show":
			c.section("\nThe data:", dataLines())
		case "run":
			c.section("\nIts options:", runHelp())
		}
		return nil
	}
	found := matching(c.words)
	if len(found) == 0 {
		return c.noSuchCall()
	}
	for i, t := range found {
		if i > 0 {
			c.say("")
		}
		c.say("%s\n  %s", Usage(t), t.Text)
		if more := special[t.Name].more; more != "" {
			c.say("  %s", more)
		}
		var rows [][]string
		for _, p := range t.Params {
			if isCode(p) {
				rows = append(rows, []string{"<folder>", folderText})
				continue
			}
			text := p.Text
			if len(p.Values) > 0 {
				text += " One of: " + strings.Join(p.Values, ", ") + "."
			}
			rows = append(rows, []string{"<" + p.Name + ">", text})
		}
		if len(rows) > 0 {
			var b strings.Builder
			show.Table(&b, rows, nil, "    ")
			c.say("%s", strings.TrimRight(b.String(), "\n"))
		}
	}
	return nil
}

func dataLines() [][]string {
	var rows [][]string
	for _, d := range calls.Data {
		rows = append(rows, []string{d.Name, d.Text})
	}
	return rows
}

func lines(of []calls.Call) [][]string {
	rows := make([][]string, len(of))
	for i, t := range of {
		rows[i] = []string{Usage(t), t.Text}
	}
	return rows
}

func (c *call) section(title string, rows [][]string) {
	if title != "" {
		c.say("%s", title)
	}
	var b strings.Builder
	show.Table(&b, rows, nil, "  ")
	c.say("%s", b.String())
}

// matching are the calls whose name begins with these words. The id of a thing may stand among
// them.
func matching(words []string) []calls.Call {
	for _, typed := range [][]string{words, slices.Delete(slices.Clone(words), min(1, len(words)-1), min(2, len(words)))} {
		var found []calls.Call
		for _, t := range table() {
			n := min(len(typed), len(t.Words))
			if n > 0 && slices.EqualFunc(typed[:n], t.Words[:n], func(a, b string) bool { return word(a) == b }) {
				found = append(found, t)
			}
		}
		if len(found) > 0 {
			return found
		}
	}
	return nil
}
