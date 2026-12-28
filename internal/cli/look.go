package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oduvan/simgit-delivery-cli/internal/calls"
	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
	"github.com/oduvan/simgit-delivery-cli/internal/show"
	"github.com/oduvan/simgit-delivery-cli/internal/words"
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
	var shape any
	if i := slices.IndexFunc(calls.Data, func(d calls.Datum) bool { return d.Name == c.words[0] }); i >= 0 {
		shape = empty(calls.Data[i].Answer)
	}
	answer, err := c.get("/api/cities/"+city+"/data/"+url.PathEscape(c.words[0]), shape)
	if err != nil {
		return err
	}
	if c.words[0] == "me.days" && !c.json() {
		return c.days(answer)
	}
	return c.put(answer)
}

// days prints the days that are over, a line for each. What came in and went out is a table of its own in the answer,
// and this is the part that a person looks for. What was spent on licenses and cars is no running cost, and stands there
// only when there was something.
func (c *call) days(answer []byte) error {
	var all []deliveryapi.Day
	if err := json.Unmarshal(answer, &all); err != nil || len(all) == 0 {
		return c.put(answer)
	}
	columns := []struct {
		name  string
		of    func(d deliveryapi.Day) int64
		spare bool // left out when it is 0 on every day
	}{
		{"day", func(d deliveryapi.Day) int64 { return d.Day }, false},
		{"income", func(d deliveryapi.Day) int64 { return d.Money.Income }, false},
		{"salaries", func(d deliveryapi.Day) int64 { return d.Money.Salaries }, false},
		{"fuel", func(d deliveryapi.Day) int64 { return d.Money.Fuel }, false},
		{"services", func(d deliveryapi.Day) int64 { return d.Money.Service }, false},
		{"fines", func(d deliveryapi.Day) int64 { return d.Money.Fines }, false},
		{"interest", func(d deliveryapi.Day) int64 { return d.Money.Interest }, false},
		{"profit", func(d deliveryapi.Day) int64 { return d.Money.Profit }, false},
		{"licenses", func(d deliveryapi.Day) int64 { return d.Money.Licenses }, true},
		{"cars bought", func(d deliveryapi.Day) int64 { return d.Money.CarsBought }, true},
		{"cars sold", func(d deliveryapi.Day) int64 { return d.Money.CarsSold }, true},
		{"wealth", func(d deliveryapi.Day) int64 { return d.Wealth }, false},
		{"owed", func(d deliveryapi.Day) int64 { return d.Owed }, false},
	}
	rows, right := make([][]string, len(all)+1), []bool{}
	for _, column := range columns {
		if column.spare && !slices.ContainsFunc(all, func(d deliveryapi.Day) bool { return column.of(d) != 0 }) {
			continue
		}
		rows[0], right = append(rows[0], column.name), append(right, true)
		for i, d := range all {
			rows[i+1] = append(rows[i+1], number(column.of(d)))
		}
	}
	var b strings.Builder
	show.Table(&b, rows, right, "")
	c.say("%s", strings.TrimRight(b.String(), "\n"))
	return nil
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
		switch {
		case city.Left:
			row[6] = "you left it"
		case city.Company == "":
			row[6] = "listed, you are not in it"
			if city.Lobby {
				row[6] = "listed lobby, you are not in it"
			}
		case city.Lobby:
			row[6] = "lobby, not started"
		case city.Asleep:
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
	code, programs, err := c.programs(city)
	if err != nil {
		return err
	}
	if c.json() {
		return c.asJSON(map[string]any{"name": picture.Name, "city": picture.City, "companies": picture.Companies, "me": answer, "code": json.RawMessage(code)})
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
		{"Wealth", number(me.Wealth), "cash " + money(&me)},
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
	for i, p := range programs {
		name := ""
		if i == 0 {
			name = "Code"
		}
		does := state(p)
		if p.Push != nil && p.Push.State == "refused" {
			does += " · the newest push was refused"
		}
		rows = append(rows, []string{name, show.Clean(p.Repository), does})
	}
	if len(programs) == 0 {
		rows = append(rows, []string{"Code", "none", "no repository is connected"})
	}
	var b strings.Builder
	show.Table(&b, rows, nil, "")
	_, err = fmt.Fprint(c.Out, b.String())
	return err
}

func whatItDoes(car deliveryapi.MyCar) string {
	return fmt.Sprintf("%s · fuel %s of %s", does(car), number(car.Fuel), number(car.Tank))
}

// does says where a car is and what it carries: what is news when it changes.
func does(car deliveryapi.MyCar) string {
	does := "on the road"
	if n := len(car.Route); n > 0 {
		does = "drives to place " + show.Clean(car.Route[n-1])
	} else if car.Place != nil {
		does = "stands at place " + show.Clean(*car.Place)
	}
	if car.Driver == nil {
		does += ", with no driver"
	}
	if n := len(car.Orders); n > 0 {
		orders := "order "
		if n > 1 {
			orders = "orders "
		}
		does += " · carries " + number(car.CargoWeight) + " kg for " + orders + show.Clean(strings.Join(car.Orders, ", "))
	}
	return does
}

// money says the cash of a company, what is held for its bids, and what it owes with all its loans.
func money(me *deliveryapi.Me) string {
	says := number(me.Cash)
	if me.Held != 0 {
		says += " · held for bids " + number(me.Held)
	}
	if me.Owed != 0 {
		says += " · owes " + number(me.Owed)
	}
	return says
}

// news is what changed in a company at a tick, a line for each thing. Where a car is on its
// way and its fuel change at every tick, and the drivers are paid at every tick, so they are no news.
// Every other payment comes with an event of the same tick, but the money for bids is only put aside. Without a "was",
// everything is new.
func news(was, now *deliveryapi.Me, events []deliveryapi.Event) []string {
	var lines []string
	if was == nil || was.Held != now.Held || slices.ContainsFunc(events, func(e deliveryapi.Event) bool { return e.Name == deliveryapi.EventPayment }) {
		lines = append(lines, "cash "+money(now))
	}
	before := map[string]deliveryapi.MyCar{}
	if was != nil {
		for _, car := range was.Cars {
			before[car.ID] = car
		}
	}
	for _, car := range now.Cars {
		if old, ok := before[car.ID]; !ok || does(old) != does(car) {
			lines = append(lines, "car "+show.Clean(car.ID)+" "+whatItDoes(car))
		}
		delete(before, car.ID)
	}
	for _, id := range slices.Sorted(maps.Keys(before)) {
		lines = append(lines, "car "+show.Clean(id)+" is gone")
	}
	return lines
}

func number(n int64) string { return show.Number(strconv.FormatInt(n, 10)) }

// lastTicks is how far back changes looks when nobody says since when. One answer holds as many.
const lastTicks = 100

// changes prints what happened since a tick, and what changed in the player's own company. With
// --follow it goes on asking.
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
	own, on := "", "delivery changes"
	if params["own"] == true {
		own, on = "&own=true", on+" --own"
	}
	var me *deliveryapi.Me
	for {
		began := time.Now()
		var got deliveryapi.Changes
		answer, err := c.get("/api/cities/"+city+"/changes?since="+strconv.FormatInt(since, 10)+own, &got)
		if err != nil {
			return err
		}
		if c.json() {
			c.say("%s", oneLine(answer))
		} else {
			for _, t := range got.Ticks {
				for _, e := range t.Events {
					c.say("tick %-6s %s", number(t.Tick), words.Event(e))
				}
				if t.Me == nil {
					continue
				}
				for _, line := range news(me, t.Me, t.Events) {
					c.say("tick %-6s %s", number(t.Tick), line)
				}
				me = t.Me
			}
		}
		if !c.options.has("follow") {
			if !c.json() {
				more := " With --json you also get where every car was."
				if own != "" {
					more = ""
				}
				c.say("That is up to tick %s.%s To go on from here: %s --since %d", number(got.Newest), more, on, got.Newest)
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
