// Package show lays out an answer of the game for a person. It knows the form of JSON and nothing
// of the game, so whatever a later version of the game answers can be read too.
package show

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// field and object keep the order in which the game wrote the fields.
type field struct {
	name  string
	value any
}
type object []field

const (
	gap    = "  "
	short  = 8 // more single values than this are counted and not listed
	nobody = "–"
)

// Answer writes an answer.
func Answer(w io.Writer, answer json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(answer))
	dec.UseNumber()
	v, err := read(dec)
	if err != nil {
		return err
	}
	var b strings.Builder
	block(&b, v, "")
	_, err = io.WriteString(w, b.String())
	return err
}

func read(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		o := object{}
		for dec.More() {
			name, err := dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := read(dec)
			if err != nil {
				return nil, err
			}
			o = append(o, field{name.(string), v})
		}
		_, err = dec.Token()
		return o, err
	case json.Delim('['):
		l := []any{}
		for dec.More() {
			v, err := read(dec)
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		_, err = dec.Token()
		return l, err
	}
	return t, nil
}

// inline is a value that fits into a line, and whether it does.
func inline(v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return nobody, true
	case bool:
		if v {
			return "yes", true
		}
		return "no", true
	case json.Number:
		return Number(v.String()), true
	case string:
		if v == "" {
			return nobody, true
		}
		return Clean(v), true
	case []any:
		if len(v) == 0 {
			return "none", true
		}
		if len(v) > short {
			return "", false
		}
		parts := make([]string, len(v))
		for i, e := range v {
			switch e.(type) {
			case object, []any:
				return "", false
			}
			parts[i], _ = inline(e)
		}
		return strings.Join(parts, ", "), true
	case object:
		parts := make([]string, len(v))
		for i, f := range v {
			switch f.value.(type) {
			case object, []any:
				return "", false
			}
			s, _ := inline(f.value)
			parts[i] = Name(f.name) + " " + s
		}
		return strings.Join(parts, ", "), len(v) <= 3
	}
	return fmt.Sprint(v), true
}

func block(b *strings.Builder, v any, indent string) {
	if o, ok := v.(object); ok && len(o) > 0 {
		fields(b, o, indent)
		return
	}
	if l, ok := v.([]any); ok && len(l) > 0 {
		list(b, l, indent)
		return
	}
	s, _ := inline(v)
	if s == "" {
		s = "nothing"
	}
	b.WriteString(indent + s + "\n")
}

func fields(b *strings.Builder, o object, indent string) {
	wide := 0
	for _, f := range o {
		if _, ok := inline(f.value); ok {
			wide = max(wide, width(Name(f.name)))
		}
	}
	for _, f := range o {
		name := Name(f.name)
		if s, ok := inline(f.value); ok {
			b.WriteString(indent + pad(name, wide) + gap + s + "\n")
			continue
		}
		b.WriteString(indent + name + "\n")
		block(b, f.value, indent+gap)
	}
}

// list writes a table when the list holds things with fields, and a line for each value otherwise.
func list(b *strings.Builder, l []any, indent string) {
	var names []string
	seen := map[string]int{}
	for _, e := range l {
		o, ok := e.(object)
		if !ok {
			for _, e := range l {
				block(b, e, indent)
			}
			return
		}
		for _, f := range o {
			if _, ok := seen[f.name]; !ok {
				seen[f.name] = len(names)
				names = append(names, f.name)
			}
		}
	}
	rows := make([][]string, 1, len(l)+1)
	right := make([]bool, len(names))
	for i, n := range names {
		rows[0] = append(rows[0], Name(n))
		right[i] = true
	}
	for _, e := range l {
		row := make([]string, len(names))
		for _, f := range e.(object) {
			i := seen[f.name]
			s, ok := inline(f.value)
			if !ok {
				s = count(f.value)
			}
			row[i] = s
			if _, ok := f.value.(json.Number); !ok {
				right[i] = false
			}
		}
		rows = append(rows, row)
	}
	Table(b, rows, right, indent)
}

func count(v any) string {
	if l, ok := v.([]any); ok {
		return "[" + Number(fmt.Sprint(len(l))) + "]"
	}
	return "{…}"
}

// Table writes rows under each other. "right" says which columns stand at the right.
func Table(b *strings.Builder, rows [][]string, right []bool, indent string) {
	var wide []int
	for _, row := range rows {
		for i, cell := range row {
			if i == len(wide) {
				wide = append(wide, 0)
			}
			wide[i] = max(wide[i], width(cell))
		}
	}
	for _, row := range rows {
		line := indent
		for i, cell := range row {
			if i > 0 {
				line += gap
			}
			if i < len(right) && right[i] {
				line += strings.Repeat(" ", wide[i]-width(cell)) + cell
			} else {
				line += pad(cell, wide[i])
			}
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
}

func width(s string) int { return utf8.RuneCountInString(s) }

func pad(s string, to int) string { return s + strings.Repeat(" ", to-width(s)) }

// Name is the name of a field as a person reads it.
func Name(s string) string { return Clean(strings.ReplaceAll(s, "_", " ")) }

// Number is a whole number with a thin space between its thousands. Any other text stays as it is.
func Number(s string) string {
	digits, sign := strings.TrimPrefix(s, "-"), ""
	if digits != s {
		sign = "-"
	}
	if strings.Trim(digits, "0123456789") != "" {
		return s
	}
	var parts []string
	for len(digits) > 3 {
		parts = append([]string{digits[len(digits)-3:]}, parts...)
		digits = digits[:len(digits)-3]
	}
	return sign + strings.Join(append([]string{digits}, parts...), "\u202f")
}

// Clean makes a text safe for a terminal. Other players choose names, and a name must not colour
// the screen, move the cursor or turn the line around.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return '⏎'
		case unicode.IsPrint(r):
			return r
		case unicode.Is(unicode.Zs, r):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return '·'
	}, s)
}

// Lines is Clean for a text that may have several lines.
func Lines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = Clean(strings.ReplaceAll(l, "\t", "    "))
	}
	return strings.Join(lines, "\n")
}
