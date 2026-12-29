package cli

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
	"github.com/oduvan/simgit-delivery-cli/internal/words"
)

// special are the operations that the CLI does in its own way, because a terminal has more use for
// them than one answer. Their values may all be left out, and "more" says what else they can.
var special = map[string]struct {
	options []string
	more    string
	do      func(*call, map[string]any) error
}{
	"cities":      {nil, "", (*call).cities},
	"code_status": {[]string{"errors"}, "With --errors it shows every error that is kept, in full, with what the program printed just before.", (*call).codeStatus},
	"check_code":  {nil, "Without a folder it is the one you are in. It can be one file too, and with one in Go the whole folder around it is checked. Hidden folders, Python environments and the vendor folder of Go are left out.", (*call).codeCheck},
	"decisions":   {nil, "For a person it is the newest 10 when you do not say how many, and with --json it is 50. Give every value by its name, such as: delivery decisions --car 1 --result lost", (*call).decisions},
	"log_lines":   {[]string{"follow"}, "Without a tick it shows the newest 100 lines. A line of the game itself begins with *. When your program prints such a line, it is shown with \\ in front. With --follow it goes on and prints what comes.", (*call).log},
	"changes":     {[]string{"follow"}, "Without a tick it shows the last 100. With --follow it goes on and prints what comes, from now or from the tick you name.", (*call).changes},
}

// typed does a call of the generated table.
func (c *call) typed() error {
	if len(c.words) == 2 && c.words[0] == "memory" && c.words[1] == "list" {
		c.words = []string{"memory"}
		return own["show"].do(c)
	}
	t, id, rest, err := find(c.words, table())
	if err != nil {
		return err
	}
	isCommand := slices.ContainsFunc(calls.Commands, func(x calls.Call) bool { return x.Name == t.Name })
	allowed := []string{"json", "server", "city"}
	if isCommand {
		allowed = append(allowed, "reason")
	}
	for _, p := range t.Params {
		if !isCode(p) {
			allowed = append(allowed, option(p.Name))
		}
	}
	s, isSpecial := special[t.Name]
	if err := c.allows(append(allowed, s.options...)); err != nil {
		return err
	}
	params, err := values(t, rest, c.options)
	if err != nil {
		return err
	}
	if t.Thing != "" {
		params[t.Thing] = id
	}
	if isSpecial {
		return s.do(c, params)
	}
	city, err := c.city()
	if err != nil {
		return err
	}
	if !isCommand {
		return c.operation(city, t, params)
	}
	if reason := c.options.last("reason"); reason != "" {
		params["reason"] = reason
	}
	return c.command(city, t, params)
}

func (c *call) command(city string, t calls.Call, params map[string]any) error {
	var a deliveryapi.CommandAnswer
	answer, err := c.send("/api/cities/"+city+"/commands", map[string]any{"name": t.Name, "params": params}, &a)
	if err != nil {
		return perhaps(err)
	}
	if c.json() {
		c.say("%s", oneLine(answer))
	} else if a.Accepted {
		c.say("accepted")
	} else {
		c.say("refused: %s", words.Because(a.Code))
	}
	if !a.Accepted {
		return &ended{Refused, ""}
	}
	return nil
}

func (c *call) operation(city string, t calls.Call, params map[string]any) error {
	answer, err := c.send("/api/cities/"+city+"/operations/"+url.PathEscape(t.Name), params, empty(t.Answer))
	if err != nil {
		if t.Answer == struct{}{} { // it answers nothing, so it changes something
			err = perhaps(err)
		}
		return err
	}
	// Somebody who asks whether a command can be sent wants the number a sent one would end with.
	var asked struct {
		Accepted *bool           `json:"accepted"`
		Code     *string         `json:"code"`
		Trip     json.RawMessage `json:"trip"`
	}
	_ = json.Unmarshal(answer, &asked)
	no := asked.Accepted != nil && !*asked.Accepted
	switch {
	case c.json():
		c.say("%s", oneLine(answer))
	case no:
		c.say("it would be refused: %s", words.Because(asked.Code))
		// What is refused only now still leads somewhere.
		if asked.Trip != nil {
			if err := show.Answer(c.Out, []byte(`{"trip":`+string(asked.Trip)+`}`)); err != nil {
				return err
			}
		}
	case string(oneLine(answer)) == "{}":
		c.say("done")
	default:
		if err := show.Answer(c.Out, answer); err != nil {
			return err
		}
	}
	if no {
		return &ended{Refused, ""}
	}
	return nil
}

// perhaps adds to the error of a call that changes something that it may have done so all the same.
func perhaps(err error) error {
	var e *client.Error
	if errors.As(err, &e) && e.Perhaps {
		return &ended{NoServer, e.Sentence + ". The game may have done it all the same, so look before you send it again"}
	}
	return err
}

// oneLine is an answer as one line, as programs read it. It is JSON already.
func oneLine(answer json.RawMessage) json.RawMessage {
	out, err := json.Marshal(answer)
	if err != nil {
		return answer
	}
	return out
}

// table is everything that can be typed for the game.
func table() []calls.Call {
	all := slices.Concat(calls.Commands, calls.Operations)
	for i, t := range all {
		if _, ok := special[t.Name]; !ok {
			continue
		}
		all[i].Params = slices.Clone(t.Params)
		for j := range t.Params {
			all[i].Params[j].Optional = true
		}
	}
	return all
}

// word is how a word of a call is compared: go_to is the same as go-to.
func word(s string) string { return strings.ReplaceAll(s, "_", "-") }

func option(param string) string { return word(param) }

// find looks up which of these calls the words name. It returns the id of the thing the call is sent to, and
// the words after the name.
func find(words []string, among []calls.Call) (t calls.Call, id string, rest []string, err error) {
	var near []calls.Call
	for _, t := range among {
		if t.Words[0] != word(words[0]) {
			continue
		}
		near = append(near, t)
		name, rest := t.Words[1:], words[1:]
		if t.Thing != "" {
			if len(rest) == 0 {
				continue
			}
			id, rest = rest[0], rest[1:]
		}
		if len(rest) >= len(name) && slices.EqualFunc(name, rest[:len(name)], func(a, b string) bool { return a == word(b) }) {
			return t, id, rest[len(name):], nil
		}
	}
	if len(near) == 0 {
		return t, "", nil, badLine("there is no call %q. All of them: delivery help", strings.Join(words, " "))
	}
	lines := make([]string, len(near))
	for i, t := range near {
		lines[i] = "  " + Usage(t)
	}
	return t, "", nil, badLine("there is no call %q. These begin with %q:\n%s", strings.Join(words, " "), words[0], strings.Join(lines, "\n"))
}

// Usage is how a call is typed.
func Usage(t calls.Call) string {
	line := []string{"delivery", t.Words[0]}
	if t.Thing != "" {
		line = append(line, "<"+t.Thing+">")
	}
	line = append(line, t.Words[1:]...)
	for _, p := range t.Params {
		if isCode(p) {
			line = append(line, "[folder]")
		} else if p.Optional {
			line = append(line, "["+p.Name+"]")
		} else {
			line = append(line, "<"+p.Name+">")
		}
	}
	return strings.Join(line, " ")
}

// values gives every parameter its value: in the order of the table, or by name as an option.
func values(t calls.Call, words []string, given options) (map[string]any, error) {
	params := map[string]any{}
	for _, p := range t.Params {
		if p.Kind == "command" {
			// A whole command follows, with its thing and its values.
			if len(words) == 0 {
				return nil, badLine("a command belongs after it: %s", Usage(t))
			}
			inner, id, rest, err := find(words, calls.Commands)
			if err != nil {
				if _, _, _, known := find(words, table()); known == nil {
					return nil, badLine("%q is no command, and only a command can be asked about. The commands: delivery help", strings.Join(words, " "))
				}
				return nil, err
			}
			of, err := values(inner, rest, options{})
			if err != nil {
				return nil, err
			}
			if inner.Thing != "" {
				of[inner.Thing] = id
			}
			params[p.Name] = map[string]any{"name": inner.Name, "params": of}
			words = nil
			continue
		}
		if isCode(p) {
			from := "."
			if len(words) > 0 {
				from, words = words[0], words[1:]
			}
			files, err := readCode(from)
			if err != nil {
				return nil, err
			}
			params[p.Name] = files
			continue
		}
		text := given.last(option(p.Name))
		switch {
		case given.has(option(p.Name)):
		case len(words) > 0:
			text, words = words[0], words[1:]
		case p.Optional:
			continue
		default:
			return nil, badLine("%s is missing. It is typed like this: %s", p.Name, Usage(t))
		}
		v, err := value(p, text)
		if err != nil {
			return nil, err
		}
		params[p.Name] = v
	}
	if len(words) > 0 {
		return nil, badLine("%q is too much. It is typed like this: %s", words[0], Usage(t))
	}
	return params, nil
}

// value reads one value in the kind the table says. Whether the game takes it, the game says.
func value(p calls.Param, text string) (any, error) {
	return valueOf(p.Name, p.Kind, p, text)
}

func valueOf(name, kind string, p calls.Param, text string) (any, error) {
	switch kind {
	case "int":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, badLine("%s must be a whole number, and not %q", name, text)
		}
		return n, nil
	case "bool":
		switch strings.ToLower(text) {
		case "yes", "true", "on":
			return true, nil
		case "no", "false", "off":
			return false, nil
		}
		return nil, badLine("%s must be yes or no, and not %q", name, text)
	case "enum":
		if !slices.Contains(p.Values, text) {
			return nil, badLine("%s must be one of %s, and not %q", name, strings.Join(p.Values, ", "), text)
		}
		return text, nil
	case "list":
		// A list of amounts, such as the goods of an order, is typed as JSON: commas are inside of it.
		if p.Of == "shape" {
			if !json.Valid([]byte(text)) {
				return nil, badLine("%s must be JSON, and not %q", name, text)
			}
			return json.RawMessage(text), nil
		}
		out := []any{}
		for _, part := range strings.Split(text, ",") {
			if part == "" {
				continue
			}
			v, err := valueOf(name, p.Of, p, part)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case "shape", "any":
		if !json.Valid([]byte(text)) {
			return nil, badLine("%s must be JSON, and not %q", name, text)
		}
		return json.RawMessage(text), nil
	}
	if kind == "id" && text == "" {
		return nil, badLine("%s must not be empty", name)
	}
	return text, nil
}
