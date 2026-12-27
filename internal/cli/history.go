package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
	"github.com/oduvan/simgit-delivery-cli/internal/words"
)

// fewChains is how many chains of decisions a person gets when they do not say. Each one takes several lines.
const fewChains = 10

// decisions prints the history of decisions, the newest first.
func (c *call) decisions(params map[string]any) error {
	city, err := c.city()
	if err != nil {
		return err
	}
	if _, said := params["most"]; !said && !c.json() {
		params["most"] = fewChains
	}
	var got deliveryapi.Decisions
	answer, err := c.send("/api/cities/"+city+"/operations/decisions", params, &got)
	if err != nil {
		return err
	}
	if c.json() {
		return c.put(answer)
	}
	if len(got.Chains) == 0 {
		c.say("There is no such decision.")
		return nil
	}
	for i, chain := range got.Chains {
		if i > 0 {
			c.say("")
		}
		for _, line := range chainLines(chain) {
			c.say("%s", line)
		}
	}
	if got.Before != nil {
		c.say("\nThere are older ones. Add --before %d to see them.", *got.Before)
	}
	return nil
}

// chainLines lays out one chain: what it is, what it took, and then each decision with what came of it.
func chainLines(d deliveryapi.DecisionChain) []string {
	by := show.Clean(d.By)
	if d.Version != nil {
		by += ", version " + number(*d.Version)
	}
	head := []string{result(d)}
	if d.Car != nil {
		head = append(head, "car "+show.Clean(*d.Car))
	}
	when := "tick " + number(d.Tick)
	if d.Until != d.Tick {
		when = "ticks " + number(d.Tick) + " to " + number(d.Until)
	}
	lines := []string{strings.Join(append(head, by, when), " · ")}
	if d.Ticks != nil && d.Fuel != nil && d.FuelPrice != nil && d.Salary != nil && *d.Ticks > 0 {
		lines = append(lines, fmt.Sprintf("  It took %s ticks, %s of fuel, which costs about %s, and %s for the driver.",
			number(*d.Ticks), number(*d.Fuel), number(*d.FuelPrice), number(*d.Salary)))
	}
	if d.Did != nil {
		what := "What was done: "
		if d.Result == "refused" {
			what = "What was refused: "
		}
		return append(lines, "  "+what+show.Clean(strings.Join(d.Did, ", "))+". The steps are not kept any more.")
	}
	at := func(tick int64, text string) { lines = append(lines, fmt.Sprintf("  %7s  %s", number(tick), text)) }
	var last deliveryapi.Outcome // so that an event is not said twice: it came of one command, and led to the next
	for _, s := range d.Steps {
		if s.Told != nil && s.SameEvent == nil && !reflect.DeepEqual(*s.Told, last.Event) {
			at(s.Tick, words.Event(*s.Told))
		}
		at(s.Tick, "  "+decided(s, d.Car))
		for _, o := range s.Came {
			text := words.Event(o.Event)
			if o.Loaded != nil && o.Of != nil {
				text += fmt.Sprintf(", with %s of %s kg", number(*o.Loaded), number(*o.Of))
			}
			at(o.Tick, text)
			last = o
		}
	}
	return lines
}

// result says what came of a chain.
func result(d deliveryapi.DecisionChain) string {
	text := map[string]string{
		"under_way": "under way", "earned": "earned " + number(d.Money), "lost": "lost " + number(-d.Money), "nothing": "no command",
	}[d.Result]
	if text == "" {
		text = show.Name(d.Result)
	}
	if d.Times != nil {
		text += ", " + number(*d.Times) + " times"
	}
	return text
}

// decided says one decision, with its reason and the place in the code.
func decided(s deliveryapi.DecisionStep, car *string) string {
	var parts []string
	switch {
	case s.Command != nil:
		text := show.Clean(*s.Command)
		if s.Accepted != nil && !*s.Accepted {
			text = "refused: " + text
		}
		var params map[string]any
		_ = json.Unmarshal(s.Params, &params)
		for _, name := range slices.Sorted(maps.Keys(params)) {
			if name == "car" && car != nil && params[name] == *car {
				continue // the first line says it
			}
			text += fmt.Sprintf(" %s %s", show.Name(name), show.Clean(fmt.Sprint(params[name])))
		}
		parts = append(parts, text)
		if s.Code != nil {
			parts = append(parts, words.Because(s.Code))
		}
	case s.Name != nil && s.Value != nil:
		parts = append(parts, "memory "+show.Clean(*s.Name)+" = "+show.Clean(*s.Value))
	case s.Name != nil:
		parts = append(parts, "memory "+show.Clean(*s.Name)+" is removed")
	case s.Error == nil:
		parts = append(parts, "no command")
	}
	if s.Error != nil {
		parts = append(parts, "error: "+show.Clean(*s.Error))
	}
	if s.Reason != nil {
		parts = append(parts, strconv.Quote(show.Clean(*s.Reason)))
	}
	if s.File != nil {
		where := show.Clean(*s.File)
		if s.Line != nil {
			where += ":" + strconv.FormatInt(*s.Line, 10)
		}
		if s.Version != nil { // a push came after the chain began
			where += " of version " + number(*s.Version)
		}
		parts = append(parts, where)
	}
	return strings.Join(parts, " · ")
}

// log prints the log of the company. With --follow it goes on with what comes.
func (c *call) log(params map[string]any) error {
	city, err := c.city()
	if err != nil {
		return err
	}
	follow, empty := c.options.has("follow"), true
	for {
		var got deliveryapi.LogLines
		answer, err := c.send("/api/cities/"+city+"/operations/log_lines", params, &got)
		if err != nil {
			return err
		}
		if c.json() && (!follow || len(got.Lines) > 0) {
			c.say("%s", oneLine(answer))
		}
		for _, l := range got.Lines {
			empty = false
			if !c.json() {
				c.say("%s", logLine(l))
			}
			params = map[string]any{"after": l.Number}
		}
		switch {
		case got.More && (follow || !c.json()):
			continue
		case !follow:
			if empty && !c.json() {
				c.say("The log has nothing to show.")
			}
			return nil
		}
		if _, on := params["after"]; !on {
			params["after"] = 0 // nothing was there yet, so whatever comes is new
		}
		select {
		case <-time.After(pause):
		case <-c.ctx.Done():
			return c.ctx.Err()
		}
	}
}

// logLine is a line of the log. What the game says about a program begins with a star. When a program prints such
// a line itself, it gets a backslash in front, so that a program cannot pretend.
func logLine(l deliveryapi.LogLine) string {
	text := show.Clean(strings.ReplaceAll(l.Text, "\t", "    "))
	begins := strings.TrimLeft(text, " ")
	switch {
	case l.Kind != "line":
		text = "* " + text
	case strings.HasPrefix(begins, "*"):
		text = text[:len(text)-len(begins)] + `\` + begins
	}
	return fmt.Sprintf("tick %-6s %s  %s", number(l.Tick), show.Clean(l.Repository), text)
}
