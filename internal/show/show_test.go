package show

import (
	"strings"
	"testing"
)

func laid(t *testing.T, answer string) string {
	t.Helper()
	var b strings.Builder
	if err := Answer(&b, []byte(answer)); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(b.String(), "\u202f", "_")
}

func TestAnythingIsLaidOut(t *testing.T) {
	for _, c := range []struct{ name, answer, want string }{
		{"a thing", `{"cash": 1234567, "day_ends_in": 3, "loan": null, "solo": true}`, "cash         1_234_567\nday ends in  3\nloan         –\nsolo         yes\n"},
		{"a list of things", `[{"id":"1","fuel":90},{"id":"2","fuel":1000,"place":"14"}]`, "id   fuel  place\n1      90\n2   1_000  14\n"},
		{"things in a thing", `{"id":"9","at":{"x":5,"y":-1000},"cars":[{"id":"1","orders":["3","4"]}],"roads":[]}`, "id     9\nat     x 5, y -1_000\ncars\n  id  orders\n  1   3, 4\nroads  none\n"},
		{"many values are counted in a table", `[{"items":["1","2","3","4","5","6","7","8","9"],"far":{"a":{"b":1}}}]`, "items  far\n[9]    {…}\n"},
		{"many values alone are listed", `["1","2","3","4","5","6","7","8","9"]`, "1\n2\n3\n4\n5\n6\n7\n8\n9\n"},
		{"nothing", `[]`, "none\n"},
		{"an empty thing", `{}`, "nothing\n"},
		{"a value", `-1`, "-1\n"},
		{"a fraction", `1234.5`, "1234.5\n"},
	} {
		if got := laid(t, c.answer); got != c.want {
			t.Errorf("%s: %s is\n%q, and not\n%q", c.name, c.answer, got, c.want)
		}
	}
}

func TestANameCannotChangeTheTerminal(t *testing.T) {
	got := laid(t, `{"na\u001b[2Jme": "Red\u001b[31m\u0007 Li\u202ene\nTwo", "o\u0308": "Київ 🚚"}`)
	if strings.ContainsAny(got, "\x1b\x07\u202e") || strings.Count(got, "\n") != 2 {
		t.Errorf("it writes %q", got)
	}
	if !strings.Contains(got, "Київ 🚚") || !strings.Contains(got, "Red·[31m· Line⏎Two") {
		t.Errorf("it writes %q", got)
	}
	if got := Clean("a\u00a0b\u2003c"); got != "a b c" {
		t.Errorf("wide spaces are %q", got)
	}
	if got := Lines("a\x1b[1m\r\n\tb"); got != "a·[1m\n    b" {
		t.Errorf("lines are %q", got)
	}
}
