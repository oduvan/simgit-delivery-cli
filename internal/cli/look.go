package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
)

func (c *call) asJSON(v any) error {
	text, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.say("%s", text)
	return nil
}

// put writes an answer: as it is for a program, laid out for a person.
func (c *call) put(answer json.RawMessage) error {
	if c.json() {
		c.say("%s", oneLine(answer))
		return nil
	}
	return show.Answer(c.Out, answer)
}

func (c *call) show() error {
	if err := c.most(1, own["show"].usage); err != nil {
		return err
	}
	if len(c.words) == 0 {
		names := make([]string, len(calls.Data))
		for i, d := range calls.Data {
			names[i] = d.Name
		}
		return badLine("say what to show: %s", strings.Join(names, ", "))
	}
	city, err := c.city()
	if err != nil {
		return err
	}
	answer, err := c.get("/api/cities/"+city+"/data/"+url.PathEscape(c.words[0]), nil)
	if err != nil {
		return err
	}
	return c.put(answer)
}

func (c *call) cities(map[string]any) error {
	var all []deliveryapi.CityEntry
	answer, err := c.get("/api/cities", &all)
	if err != nil {
		return err
	}
	if c.json() {
		return c.put(answer)
	}
	if len(all) == 0 {
		c.say("You have no city yet. Make one on the website: %s", c.server)
		return nil
	}
	chosen, _ := c.city()
	rows := [][]string{{"", "id", "city", "company", "day", "tick", ""}}
	for _, city := range all {
		row := []string{"", city.City, show.Clean(city.Name), show.Clean(city.CompanyName), number(city.Day), number(city.Tick), ""}
		if city.City == chosen {
			row[0] = "*"
		}
		if city.Asleep {
			row[6] = "asleep"
		}
		rows = append(rows, row)
	}
	var b strings.Builder
	show.Table(&b, rows, []bool{false, true, false, false, true, true}, "")
	_, err = fmt.Fprint(c.Out, b.String())
	return err
}

func (c *call) status() error {
	if err := c.most(0, own["status"].usage); err != nil {
		return err
	}
	city, err := c.city()
	if err != nil {
		return err
	}
	var picture deliveryapi.Picture
	var me deliveryapi.Me
	if _, err := c.get("/api/cities/"+city, &picture); err != nil {
		return err
	}
	answer, err := c.get("/api/cities/"+city+"/data/me", &me)
	if err != nil {
		return err
	}
	if c.json() {
		return c.asJSON(map[string]any{"name": picture.Name, "city": picture.City, "companies": picture.Companies, "me": answer})
	}
	c.say("%s · day %s, tick %s", show.Clean(picture.Name), number(picture.City.Day), number(picture.City.Tick))
	company, others := "–", "alone in the city"
	if n := len(picture.Companies); n > 1 {
		others = fmt.Sprintf("one of %d companies", n)
	}
	for _, x := range picture.Companies {
		if x.ID == me.Company {
			company = show.Clean(x.Name)
		}
	}
	rows := [][]string{
		{"Company", company, others},
		{"Cash", number(me.Cash), ""},
	}
	for i, car := range me.Cars {
		name := ""
		if i == 0 {
			name = "Cars"
		}
		rows = append(rows, []string{name, "car " + show.Clean(car.ID), whatItDoes(car)})
	}
	if len(me.Cars) == 0 {
		rows = append(rows, []string{"Cars", "none", ""})
	}
	var b strings.Builder
	show.Table(&b, rows, nil, "")
	_, err = fmt.Fprint(c.Out, b.String())
	return err
}

func whatItDoes(car deliveryapi.MyCar) string {
	does := "on the road"
	if n := len(car.Route); n > 0 {
		does = "drives to place " + show.Clean(car.Route[n-1])
	} else if car.Place != nil {
		does = "stands at place " + show.Clean(*car.Place)
	}
	if car.Driver == nil {
		does += ", with no driver"
	}
	return fmt.Sprintf("%s · fuel %s of %s", does, number(car.Fuel), number(car.Tank))
}

func number(n int64) string { return show.Number(strconv.FormatInt(n, 10)) }

// lastTicks is how far back changes looks when nobody says since when. One answer holds as many.
const lastTicks = 100

// changes prints what happened since a tick. With --follow it goes on asking.
func (c *call) changes(params map[string]any) error {
	city, err := c.city()
	if err != nil {
		return err
	}
	since, ok := params["since"].(int64)
	if !ok {
		var now deliveryapi.City
		if _, err := c.get("/api/cities/"+city+"/data/city", &now); err != nil {
			return err
		}
		since = max(0, now.Tick-lastTicks)
		if c.options.has("follow") {
			since = now.Tick
		}
	}
	for {
		began := time.Now()
		var got deliveryapi.Changes
		answer, err := c.get("/api/cities/"+city+"/changes?since="+strconv.FormatInt(since, 10), &got)
		if err != nil {
			return err
		}
		if c.json() {
			c.say("%s", oneLine(answer))
		} else {
			for _, t := range got.Ticks {
				for _, e := range t.Events {
					c.say("tick %-6s %s", number(t.Tick), says(e))
				}
			}
		}
		if !c.options.has("follow") {
			if !c.json() {
				c.say("The city is at tick %s. To go on from here: delivery changes --since %d", number(got.Newest), got.Newest)
			}
			return nil
		}
		// A server that answers at once with nothing new is not asked without a pause.
		if got.Newest == since && time.Since(began) < time.Second {
			select {
			case <-time.After(time.Second):
			case <-c.ctx.Done():
				return c.ctx.Err()
			}
		}
		since = max(since, got.Newest)
	}
}

// says is an event as a sentence, from the table. An event this version of the CLI does not know is
// shown with its fields.
func says(e deliveryapi.Event) string {
	text, _ := json.Marshal(e)
	fields := map[string]any{}
	dec := json.NewDecoder(strings.NewReader(string(text)))
	dec.UseNumber()
	_ = dec.Decode(&fields)
	i := slices.IndexFunc(calls.Events, func(x calls.Event) bool { return x.Name == e.Name })
	if i < 0 {
		delete(fields, "name")
		text, _ := json.Marshal(fields)
		return show.Clean(e.Name + " " + string(text))
	}
	said := calls.Events[i].Says
	for name, v := range fields {
		said = strings.ReplaceAll(said, "{"+name+"}", fmt.Sprint(v))
	}
	return show.Clean(said)
}
