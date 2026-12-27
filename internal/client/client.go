// Package client sends requests to a server of the game. Its one promise: an answer is what the
// game said, whole, or it is an error that says what went wrong.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

// Why says what kind of error it is. Each kind has its own number when a call ends.
type Why int

const (
	// Wrong: the server cannot read the request, or it names something that is not there.
	Wrong Why = iota + 1
	// NotAllowed: no key, a key that is not valid any more, or no right to do it.
	NotAllowed
	// NoAnswer: the server could not be reached, or did not give an answer of the game.
	NoAnswer
	// Unfit: this CLI and the game do not fit together, because one of them is too old for the other.
	Unfit
)

// Unfits are the codes with which the game, or a runner, says that a tool does not fit it.
var Unfits = []string{"tool_too_old", "tool_too_new"}

// Tool is what the CLI says about itself with every request: for which version of the player API it was
// made. The other side knows from that whether the two fit together, before it does anything.
var Tool = fmt.Sprintf("cli %d", deliveryapi.APIVersion)

// Error is a request that was not answered with what was asked for.
type Error struct {
	Why      Why
	Sentence string
	Code     string // the refusal code of the game, when it gave one
	Perhaps  bool   // the server may have done it all the same: the request went out, and no answer came
}

func (e *Error) Error() string { return e.Sentence }

func fail(why Why, format string, args ...any) error {
	return &Error{Why: why, Sentence: fmt.Sprintf(format, args...)}
}

const (
	// A request for what changed waits up to 20 seconds on the server.
	timeout = 45 * time.Second
	largest = 64 << 20 // bytes of an answer. The map of a large city is far below it
	// tries is how often a command goes out when its answer gets lost. The server does it only
	// once, because each time it carries the same sender's id.
	tries = 3
	// again is how long after the first try a command may still go out again. The server remembers
	// the sender's id for 100 ticks, and after that it would do the same command a second time.
	again = time.Minute
)

// Client talks to one server.
type Client struct {
	Server string // its address as Address gives it
	Key    string // the access key for this server, or nothing
	Agent  string // what the client calls itself
	Pause  time.Duration
	http   http.Client
	most   int64 // bytes of an answer
	now    func() time.Time
}

// wall is the time on the clock on the wall. Go's other clock stands still while a laptop sleeps,
// and the city does not.
func wall() time.Time { return time.Now().Round(0) }

// New returns a client for a server.
func New(server, key, agent string) *Client {
	return &Client{Server: server, Key: key, Agent: agent, Pause: time.Second, now: wall, most: largest, http: http.Client{
		Timeout: timeout,
		// A key goes to the server it was made for. No answer can send it elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Patient returns the same client, which waits this long for an answer. The check of code runs a compiler,
// and it may have to wait for the checks of others.
func (c *Client) Patient(wait time.Duration) *Client {
	slow := *c
	slow.http.Timeout = wait
	return &slow
}

// Whole returns the same client for an answer that may be as large as a city with everything that its company remembers.
func (c *Client) Whole() *Client {
	whole := *c
	whole.http.Timeout, whole.most = downloading, math.MaxInt64-1
	return &whole
}

// Address reads the address of a server: the scheme, the host and the port, and nothing else. An
// address without a scheme is https.
func Address(text string) (string, error) {
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fail(Wrong, "this is not the address of a server. It looks like https://delivery.simgit.io")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// own says whether an address is on this machine. What goes there passes no foreign network.
func own(server string) bool {
	u, err := url.Parse(server)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

// SenderID makes an id for one command or one operation.
func SenderID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b) // it never fails on a system Go supports
	return "cli-" + hex.EncodeToString(b)
}

// Get asks for something, and returns the answer as it came.
func (c *Client) Get(ctx context.Context, path string) (json.RawMessage, error) {
	return c.once(ctx, http.MethodGet, path, nil, "")
}

// Send sends a command or an operation. When its answer gets lost, it goes out again with the same
// sender's id, and the game does it only once.
func (c *Client) Send(ctx context.Context, path string, body any) (json.RawMessage, error) {
	text, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	sender := SenderID()
	first := c.now()
	perhaps := false
	for try := 1; ; try++ {
		answer, err := c.once(ctx, http.MethodPost, path, text, sender)
		var e *Error
		if err == nil || !errors.As(err, &e) {
			return answer, err
		}
		perhaps = perhaps || e.Perhaps
		e.Perhaps = perhaps
		if e.Why != NoAnswer || try == tries {
			return nil, err
		}
		select {
		case <-time.After(c.Pause):
		case <-ctx.Done():
			return nil, err
		}
		if waited := c.now().Sub(first); waited < 0 || waited > again {
			return nil, err
		}
	}
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, sender string) (json.RawMessage, error) {
	if c.Key != "" && strings.HasPrefix(c.Server, "http://") && !own(c.Server) {
		return nil, fail(NotAllowed, "%s is not https, and anybody on the way could read the access key. It was not sent", c.Server)
	}
	var out atomic.Bool // whether anything was sent, so that the server may have read it
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { out.Store(true) }})
	lost := func(format string, args ...any) error {
		return &Error{Why: NoAnswer, Sentence: fmt.Sprintf(format, args...), Perhaps: out.Load()}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Server+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.Agent)
	req.Header.Set("Delivery-Tool", Tool)
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Delivery-Sender-Id", sender)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, lost("%s does not answer: %v", c.Server, reason(err))
	}
	defer func() { _ = resp.Body.Close() }()
	text, err := io.ReadAll(io.LimitReader(resp.Body, c.most+1))
	if err != nil {
		return nil, lost("the answer of %s broke off: %v", c.Server, reason(err))
	}
	if int64(len(text)) > c.most {
		return nil, lost("the answer of %s is far too large for an answer of the game", c.Server)
	}
	// A web server in front of the game answers with a page of its own when the game is away.
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if kind != "application/json" || !json.Valid(text) {
		return nil, lost("%s gave no answer of the game (status %d). It may be starting again, or this is not a server of Delivery", c.Server, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		return text, nil
	}
	return nil, refused(resp.StatusCode, text, c.Server)
}

// refused turns an error of the game into ours. Its sentence is written for a person.
func refused(status int, text []byte, server string) error {
	var said struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(text, &said)
	why, perhaps := NoAnswer, status >= 500
	switch {
	case slices.Contains(Unfits, said.Code):
		why = Unfit
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		why = NotAllowed
	case status == http.StatusTooManyRequests:
	case status >= 400 && status < 500:
		why = Wrong
	}
	if said.Error == "" {
		said.Error = fmt.Sprintf("%s answered with the status %d and no reason", server, status)
	}
	return &Error{Why: why, Sentence: said.Error, Code: said.Code, Perhaps: perhaps}
}

// reason is what went wrong on the way, without the address: a call already says which server.
func reason(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		if u.Timeout() {
			return errors.New("nothing came for too long")
		}
		return u.Err
	}
	return err
}

// downloading is how long a download may take, also over a slow line.
const downloading = 15 * time.Minute

// Download writes a file of the server to w, and fails when it does not have exactly this size.
// Anybody may download it, so no key is sent.
func (c *Client) Download(ctx context.Context, path string, size int64, w io.Writer) error {
	base, err := url.Parse(c.Server)
	if err != nil {
		return err
	}
	from, err := base.Parse(path)
	if err != nil || from.Scheme != base.Scheme || from.Host != base.Host {
		return fail(NoAnswer, "%s names a file that is not its own", c.Server)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.Agent)
	h := http.Client{Timeout: downloading, CheckRedirect: c.http.CheckRedirect}
	resp, err := h.Do(req)
	if err != nil {
		return fail(NoAnswer, "%s does not answer: %v", c.Server, reason(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fail(NoAnswer, "%s does not give the file (status %d)", c.Server, resp.StatusCode)
	}
	n, err := io.Copy(marked{w}, io.LimitReader(resp.Body, size+1))
	var written *writeError
	switch {
	case errors.As(err, &written):
		return written.error
	case err != nil:
		return fail(NoAnswer, "the download broke off after %d of %d bytes: %v", n, size, reason(err))
	case n != size:
		return fail(NoAnswer, "the download has %d bytes in place of %d", n, size)
	}
	return nil
}

// marked marks the errors of a writer, so that a full disk is not taken for a broken line.
type marked struct{ io.Writer }
type writeError struct{ error }

func (m marked) Write(p []byte) (int, error) {
	n, err := m.Writer.Write(p)
	if err != nil {
		return n, &writeError{err}
	}
	return n, nil
}
