package cli

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"unicode"

	"github.com/oduvan/simgit-delivery-cli/internal/client"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/settings"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

// ownCall is a call that the CLI has of its own, and not from the table.
type ownCall struct {
	usage   string
	text    string
	options []string
	do      func(*call) error
}

// own holds them by their first word. The rules of the API description keep these words free.
var own map[string]ownCall

func init() {
	own = map[string]ownCall{
		"login":   {"delivery login", "Sign in with an access key, which you make on the website in Settings.", nil, (*call).login},
		"logout":  {"delivery logout", "Forget the access key on this machine.", nil, (*call).logout},
		"use":     {"delivery use <city>", "Choose the city that every other call is about.", nil, (*call).use},
		"status":  {"delivery status", "Your company at a glance.", []string{"city"}, (*call).status},
		"show":    {"delivery show <data>", "Read data of the city, by the name a program uses.", []string{"city"}, (*call).show},
		"run":     {"delivery run <file> --new|--from <city>", "Run a city on this machine, with your program in it.", runOptions(), (*call).run},
		"runner":  {"delivery runner list|clean", "The runners that were downloaded for local runs, or remove the old ones.", nil, (*call).runner},
		"version": {"delivery version", "The version of this CLI.", nil, (*call).version},
	}
}

func (c *call) login() error {
	if err := c.most(0, own["login"].usage); err != nil {
		return err
	}
	if err := c.prepare(); err != nil {
		return err
	}
	key, err := c.readKey()
	if err != nil {
		return err
	}
	if key == "" {
		return badLine("no access key was given")
	}
	if !printable(key) {
		return badLine("this is not an access key. Copy it again from Settings")
	}
	var owner deliveryapi.KeyOwner
	cl := client.New(c.server, key, c.agent())
	answer, err := cl.Get(c.ctx, "/api/key")
	if err != nil {
		return err
	}
	if err := fits(answer, &owner); err != nil {
		return err
	}
	if owner.Login == "" {
		return unknown()
	}
	if err := c.kept.Change(c.server, func(s *settings.Server) { s.Key = key }); err != nil {
		return err
	}
	if now, err := c.client(); err == nil && now.Key != key {
		c.note("DELIVERY_KEY is set in this terminal and goes first, so other calls here still use the key in it.")
	}
	if c.json() {
		c.say("%s", oneLine(answer))
	} else {
		c.say("Signed in as %s.", show.Clean(owner.Login))
	}
	return nil
}

// readKey asks for the key without showing it, or takes the first line that a program sends.
func (c *call) readKey() (string, error) {
	if c.Secret != nil {
		_, _ = io.WriteString(c.Err, "Access key: ")
		key, err := c.Secret()
		_, _ = io.WriteString(c.Err, "\n")
		return strings.TrimSpace(key), err
	}
	line, err := bufio.NewReader(io.LimitReader(c.In, 1000)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (c *call) logout() error {
	if err := c.most(0, own["logout"].usage); err != nil {
		return err
	}
	if err := c.prepare(); err != nil {
		return err
	}
	had := c.kept.Servers[c.server].Key != ""
	if err := c.kept.Change(c.server, func(s *settings.Server) { *s = settings.Server{} }); err != nil {
		return err
	}
	switch {
	case c.json():
		c.say("{}")
	case had:
		c.say("Signed out. The key still works until you remove it in Settings on the website.")
	default:
		c.say("You were not signed in at %s.", c.server)
	}
	return nil
}

func (c *call) use() error {
	if err := c.most(1, own["use"].usage); err != nil {
		return err
	}
	if len(c.words) == 0 {
		return badLine("name a city: %s. Your cities: delivery cities", own["use"].usage)
	}
	city, err := c.named(c.words[0])
	if err != nil {
		return err
	}
	if err := c.kept.Change(c.server, func(s *settings.Server) { s.City = city.City }); err != nil {
		return err
	}
	if other := c.Env("DELIVERY_CITY"); other != "" && other != city.City && slug(other) != slug(city.Name) {
		c.note("DELIVERY_CITY is set in this terminal and goes first, so other calls here still go to %q.", other)
	}
	if c.json() {
		return c.asJSON(city)
	}
	c.say("Now working in the city %q.", show.Clean(city.Name))
	return nil
}

// city is the city of this call, as it goes into an address: the one the line names, or the one in
// the environment, or the chosen one.
func (c *call) city() (string, error) {
	if err := c.prepare(); err != nil {
		return "", err
	}
	name := c.options.last("city")
	if name == "" {
		name = c.Env("DELIVERY_CITY")
	}
	if name == "" {
		if id := c.kept.Servers[c.server].City; id != "" && digits(id) {
			return id, nil
		}
		return "", badLine("choose a city first: delivery use <city>, or add --city <city>. Your cities: delivery cities")
	}
	if digits(name) {
		return name, nil
	}
	city, err := c.named(name)
	return city.City, err
}

func digits(s string) bool { return strings.Trim(s, "0123456789") == "" }

// named finds one of the player's cities by its id or by its name.
func (c *call) named(name string) (deliveryapi.CityEntry, error) {
	var all, found, listed []deliveryapi.CityEntry
	if _, err := c.get("/api/cities", &all); err != nil {
		return deliveryapi.CityEntry{}, err
	}
	for _, city := range all {
		if city.City == name {
			return city, nil
		}
		switch {
		case slug(city.Name) != slug(name):
		case city.Company == "": // a listed city where the player has no company
			listed = append(listed, city)
		default:
			found = append(found, city)
		}
	}
	// A name means one of the player's own cities. Only when none has it, it can mean a listed one.
	if len(found) == 0 {
		found = listed
	}
	switch len(found) {
	case 0:
		return deliveryapi.CityEntry{}, badLine("you have no city %q. Your cities: delivery cities", name)
	case 1:
		return found[0], nil
	}
	ids := make([]string, len(found))
	for i, city := range found {
		ids[i] = city.City
	}
	return deliveryapi.CityEntry{}, badLine("you have %d cities with the name %q. Say which one with its id: %s", len(found), name, strings.Join(ids, " or "))
}

// slug is a name as it is easy to type: small letters and digits, with - for everything else.
func slug(name string) string {
	parts := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) })
	if len(parts) == 0 {
		return name // a name of signs alone, such as !!!
	}
	return strings.Join(parts, "-")
}

func (c *call) version() error {
	if err := c.most(0, own["version"].usage); err != nil {
		return err
	}
	if c.json() {
		return c.asJSON(map[string]any{"version": c.Version, "api": deliveryapi.APIVersion})
	}
	c.say("delivery %s\nMade for version %d of the player API.", c.Version, deliveryapi.APIVersion)
	return nil
}
