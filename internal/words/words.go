// Package words says what the game says, in sentences for a person. The sentences come from the
// generated table, so a new event or a new command needs no change here.
package words

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// Event is an event as a sentence. One this version of the CLI does not know is shown with its
// fields.
func Event(e deliveryapi.Event) string {
	text, _ := json.Marshal(e)
	fields := read(text)
	i := slices.IndexFunc(calls.Events, func(x calls.Event) bool { return x.Name == e.Name })
	if i < 0 {
		delete(fields, "name")
		text, _ := json.Marshal(fields)
		return show.Clean(e.Name + " " + string(text))
	}
	pairs := []string{}
	for name, v := range fields {
		pairs = append(pairs, "{"+name+"}", inWords(v))
	}
	return strings.NewReplacer(pairs...).Replace(calls.Events[i].Says)
}

// inWords is a value inside a sentence: a number has its thin spaces, the members of a list stand next to each other, and an
// empty list is "none".
func inWords(v any) string {
	list, ok := v.([]any)
	if n, isNumber := v.(json.Number); isNumber { // an id is a text
		return show.Number(n.String())
	}
	if !ok {
		return show.Clean(fmt.Sprint(v))
	}
	if len(list) == 0 {
		return "none"
	}
	parts := make([]string, len(list))
	for i, one := range list {
		parts[i] = inWords(one)
	}
	return strings.Join(parts, ", ")
}

// Because is a refusal code with what it means. A code this version of the CLI does not know
// stands alone.
func Because(code *string) string {
	if code == nil {
		return "no reason was given"
	}
	if text, ok := calls.Codes[*code]; ok {
		return *code + ". " + text
	}
	return show.Clean(*code)
}

// Command is a command as a line, such as: car 1: go_to 14   "the nearest storage".
func Command(name string, params json.RawMessage) string {
	fields := read(params)
	reason, _ := fields["reason"].(string)
	delete(fields, "reason")
	line := name
	if i := slices.IndexFunc(calls.Commands, func(c calls.Call) bool { return c.Name == name }); i >= 0 {
		c := calls.Commands[i]
		if c.Thing != "" {
			line = fmt.Sprintf("%s %v: %s", c.Thing, fields[c.Thing], strings.TrimPrefix(name, c.Thing+"."))
		}
		for _, p := range c.Params {
			if v, ok := fields[p.Name]; ok && v != nil {
				line += " " + value(v)
			}
		}
	} else if len(fields) > 0 {
		line += " " + value(fields)
	}
	if reason != "" {
		line += "   \"" + reason + "\""
	}
	return show.Clean(line)
}

func value(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	text, _ := json.Marshal(v)
	return string(text)
}

func read(text []byte) map[string]any {
	fields := map[string]any{}
	dec := json.NewDecoder(strings.NewReader(string(text)))
	dec.UseNumber()
	_ = dec.Decode(&fields)
	return fields
}
