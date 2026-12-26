package cli

import (
	"slices"
	"strings"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
)

// options are the parts of a line that begin with --, each with the values it was given.
type options map[string][]string

func (o options) has(name string) bool { return len(o[name]) > 0 }

func (o options) last(name string) string {
	if v := o[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

// switches are the options that stand alone. After every other one comes its value.
var switches = []string{"json", "help", "follow", "new", "paused", "open", "debug", "offline", "quiet", "errors"}

// filled are the options that mean nothing without a value. An empty one is most often a variable
// of a script that was not set, and the call would then go to another city than the script means.
var filled = []string{"city", "server", "python", "with", "company", "seed"}

// yesOrNo says whether an option is a value of the game that is yes or no. Such a one may stand alone, and then it is yes.
func yesOrNo(name string) bool {
	return slices.ContainsFunc(calls.Operations, func(t calls.Call) bool {
		return slices.ContainsFunc(t.Params, func(p calls.Param) bool { return p.Kind == "bool" && option(p.Name) == name })
	})
}

// split takes a line apart into its options and all other words. Options can stand anywhere. Only
// what begins with -- is one, so -5 is a value, and after a -- alone everything is. A line that
// cannot be read still says whether its answer should be data.
func split(args []string) ([]string, options, error) {
	var words []string
	given := options{}
	before := args
	if i := slices.Index(args, "--"); i >= 0 {
		before = args[:i]
	}
	if slices.Contains(before, "--json") {
		given["json"] = []string{"yes"}
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(words, args[i+1:]...), given, nil
		}
		if arg == "-h" && i < 2 && i == len(args)-1 {
			arg = "--help" // anywhere else it is a value
		}
		if !strings.HasPrefix(arg, "--") {
			words = append(words, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg[2:], "=")
		if slices.Contains(switches, name) {
			if hasValue {
				return nil, given, badLine("--%s stands alone, without a value", name)
			}
			value = "yes"
		} else if !hasValue && yesOrNo(name) {
			value = "yes"
		} else if !hasValue {
			if i++; i == len(args) {
				return nil, given, badLine("--%s needs a value after it", name)
			}
			if value = args[i]; strings.HasPrefix(value, "--") {
				return nil, given, badLine("--%s needs a value after it, and %s looks like an option. If it is the value, type --%s=%s", name, value, name, value)
			}
		}
		if value == "" && slices.Contains(filled, name) {
			return nil, given, badLine("--%s has an empty value", name)
		}
		given[name] = append(given[name], value)
	}
	return words, given, nil
}

// allows refuses an option that this call does not have. Nothing that was typed is passed over in
// silence.
func (c *call) allows(names []string) error {
	var unknown []string
	for name := range c.options {
		if !slices.Contains(names, name) {
			unknown = append(unknown, "--"+name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	return badLine("this call has no %s. If it is a value, put -- before it", strings.Join(unknown, " and no "))
}

// most refuses a line with more words than a call takes.
func (c *call) most(n int, usage string) error {
	if len(c.words) > n {
		return badLine("%q is too much. It is typed like this: %s", c.words[n], usage)
	}
	return nil
}
