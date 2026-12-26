package localrun

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// count asks the city for its tick and for the money of every company, while it still answers. It
// stands still for that, or the numbers would be of different ticks.
func (r *run) count() {
	page, err := url.Parse(*r.ready.Address)
	if err != nil {
		return
	}
	client := http.Client{Timeout: 5 * time.Second}
	ask := func(method, at, company, body string, into any) bool {
		where := url.URL{Scheme: page.Scheme, Host: page.Host, Path: at, RawQuery: url.Values{"company": {company}}.Encode()}
		req, err := http.NewRequest(method, where.String(), strings.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(into) == nil
	}
	if !ask(http.MethodPost, "/api/run", "", `{"paused":true}`, &deliveryapi.LocalRun{}) {
		return
	}
	city := "/api/cities/" + path.Base(page.Path) + "/data/"
	var now deliveryapi.City
	if ask(http.MethodGet, city+"city", "", "", &now) {
		r.summary.Tick = now.Tick
	}
	for i := range r.summary.Programs {
		var me deliveryapi.Me
		if ask(http.MethodGet, city+"me", r.ready.Programs[i].Company, "", &me) {
			r.summary.Programs[i].Cash, r.summary.Programs[i].Owed = &me.Cash, &me.AutomaticLoan.Owed
		}
	}
}

// Text is the summary for a person.
func (s Summary) Text() string {
	var b strings.Builder
	b.WriteString("\nThe run ended at tick " + number(s.Tick) + ": " + s.Why + ".\n")
	b.WriteString(s.From + " · seed " + show.Clean(s.Seed) + " · rules version " + number(s.Rules))
	if s.Fingerprint != "" {
		b.WriteString(" · fingerprint " + show.Clean(s.Fingerprint))
	}
	b.WriteString("\n")
	// A loan is shown only when somebody has one.
	owes := slices.ContainsFunc(s.Programs, func(p Count) bool { return p.Owed != nil && *p.Owed > 0 })
	rows := [][]string{{"program", "company", "commands", "refused", "errors", "cash"}}
	if owes {
		rows[0] = append(rows[0], "owed to the bank")
	}
	for _, p := range s.Programs {
		row := []string{show.Clean(p.Name), show.Clean(p.Company), number(int64(p.Commands)), number(int64(p.Refused)), number(int64(p.Errors)), known(p.Cash)}
		if owes {
			row = append(row, known(p.Owed))
		}
		rows = append(rows, row)
	}
	show.Table(&b, rows, []bool{false, false, true, true, true, true, true}, "")
	return b.String()
}

// known is a number that the city may not have said.
func known(n *int64) string {
	if n == nil {
		return "–"
	}
	return number(*n)
}

func number(n int64) string {
	text, _ := json.Marshal(n)
	return show.Number(string(text))
}

// lines passes on what a program prints, whole lines at a time and with its name in front.
type lines struct {
	mu    sync.Mutex
	to    io.Writer
	front string
	begun []byte
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.begun = append(l.begun, p...)
	end := bytes.LastIndexByte(l.begun, '\n') + 1
	if end == 0 && len(l.begun) < 1<<16 {
		return len(p), nil
	}
	if end == 0 {
		end = len(l.begun)
	}
	err := l.pass(l.begun[:end])
	l.begun = append([]byte(nil), l.begun[end:]...)
	return len(p), err
}

func (l *lines) pass(text []byte) error {
	var out []byte
	for _, line := range bytes.Split(bytes.TrimSuffix(text, []byte("\n")), []byte("\n")) {
		out = append(append(append(out, l.front...), line...), '\n')
	}
	_, err := l.to.Write(out)
	return err
}

// flush passes on the last line, which has no end.
func (l *lines) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.begun) > 0 {
		_ = l.pass(l.begun)
		l.begun = nil
	}
}

// value is a variable of an environment. The last one counts.
func value(env []string, name string) string {
	for _, pair := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(pair, name+"="); ok {
			return v
		}
	}
	return ""
}

// Without is an environment without one variable. It is never nil, because a program that is started
// with nil gets the whole environment. Windows takes small and large letters for the same.
func Without(env []string, name string) []string {
	left := make([]string, 0, len(env))
	for _, pair := range env {
		if n, _, _ := strings.Cut(pair, "="); !strings.EqualFold(n, name) {
			left = append(left, pair)
		}
	}
	return left
}
