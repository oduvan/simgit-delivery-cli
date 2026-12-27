package words

import (
	"encoding/json"
	"testing"

	"github.com/oduvan/simgit-delivery-cli/internal/deliveryapi"
)

func TestEventsAsSentences(t *testing.T) {
	for text, want := range map[string]string{
		`{"name":"orders_changed","added":["12","13"],"taken":[],"gone":["9"]}`:                      "orders changed: new 12, 13, taken none, gone 9",
		`{"name":"payment","kind":"delivery_fee","amount":540,"car":"1","order":"12","cause":"c1"}`:  "payment of 540 (delivery_fee)",
		`{"name":"taken_order_expired","order":"12","car":"1","penalty":0}`:                          "order 12 ran out of time in car 1",
		`{"name":"loan_changed","loan":"automatic","owed":12500,"limit":1000,"why":"automatic"}`:     "12 500 is owed for the loan automatic, and the loan limit is 1 000 (automatic)",
		`{"name":"car_broke_down","car":"1234","why":"fuel","fine":482}`:                             "car 1234 broke down (fuel), fine 482",
		`{"name":"idle","car":"1","why":"loaded"}`:                                                   "car 1 is free (loaded)",
		`{"name":"command_failed","command":"c4","code":"order_taken","tried":"car.load","car":"1"}`: "command c4 (car.load) failed: order_taken",
		`{"name":"idle","car":"1\u001b[31m","why":"loaded"}`:                                         "car 1·[31m is free (loaded)",
		`{"name":"something_new","car":"1"}`:                                                         `something_new {"car":"1"}`,
	} {
		var e deliveryapi.Event
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			t.Fatal(err)
		}
		if got := Event(e); got != want {
			t.Errorf("%s is said as %q, not %q", text, got, want)
		}
	}
}
