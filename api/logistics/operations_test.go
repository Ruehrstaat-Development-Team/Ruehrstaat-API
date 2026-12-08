package logistics

import (
	"net/http"
	"testing"
	"time"

	"ruehrstaat-backend/db"
)

// Rackham's Peak's public holiday: as much wine as the carriers take, sold at the Peak.
const holiday = `{"type":"event","name":"Rackham's Peak holiday","system":"HIP 58832","station":"Rackham's Peak","sourceSystem":"Sol",
	"window":{"start":"2026-12-10T18:00:00Z","end":"2026-12-12T18:00:00Z"},"notes":"Only one M pad at the Peak.","targets":[{"commodity":"wine","fill":true}]}`

func TestEventOperationFillsTheCarriers(t *testing.T) {
	w := newWorld(t)
	carrier := w.carrier.String()

	op := w.ok(w.web(w.hauler, http.MethodPost, "/logistics/operations", holiday))
	id := op["id"].(string)
	if op["type"] != "event" || op["phase"] != "planning" || op["station"] != "Rackham's Peak" || op["windowEnd"] != "2026-12-12T18:00:00Z" {
		t.Fatalf("operation = %v", op)
	}
	if room := op["totals"].(map[string]any)["room"]; room != 0.0 {
		t.Fatalf("room without carriers = %v", room)
	}

	// Only the creator, staff and the owners of its carriers move the phase.
	if code, _ := w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"loading"}`); code != http.StatusForbidden {
		t.Fatalf("a member without a carrier in it moved the phase: %d", code)
	}

	// The owner's carrier management showed 25,000 t, 5,000 t stored and 2,000 t for services:
	// 18,000 t free, all of it room for the wine.
	since := time.Now().UTC().Add(-time.Hour)
	if err := db.DB.Exec("UPDATE carriers SET cargo_space = 25000, cargo_used = 5000, services_space = 2000, ship_packs_space = 0, module_packs_space = 0, cargo_reserved = 0, cargo_since = ? WHERE id = ?", since, w.carrier).Error; err != nil {
		t.Fatal(err)
	}
	op = w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, ""))
	card := op["carriers"].([]any)[0].(map[string]any)
	if card["space"] != 18000.0 || card["room"] != 18000.0 || card["cargo"] != 0.0 || card["spaceCap"] != nil || card["spaceSeenAt"] == nil {
		t.Fatalf("carrier = %v", card)
	}
	if got := numbers(target(t, op, "wine")); got != [5]float64{18000, 0, 0, 0, 18000} {
		t.Fatalf("wine = %v", got)
	}

	// 3,000 t of the stored cargo is wine: it was the operation's all along.
	w.ok(w.web(w.owner, http.MethodPut, "/carrier/"+carrier+"/cargo", `{"wholeHold":true,"items":[{"commodity":"wine","count":3000}]}`))
	op = w.ok(w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, ""))
	if got := numbers(target(t, op, "wine")); got != [5]float64{21000, 0, 3000, 0, 18000} {
		t.Fatalf("wine after the count = %v", got)
	}

	// The owner keeps some space for tritium: the operation gets 20,000 t at most.
	if code, _ := w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, `{"space":1}`); code != http.StatusForbidden {
		t.Fatalf("hauler set someone else's space: %d", code)
	}
	op = w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, `{"space":20000}`))
	if got := numbers(target(t, op, "wine")); got != [5]float64{20000, 0, 3000, 0, 17000} {
		t.Fatalf("wine with a limit = %v", got)
	}
	if totals := op["totals"].(map[string]any); totals["room"] != 17000.0 || totals["roomUnknown"] != false {
		t.Fatalf("totals = %v", totals)
	}

	// Someone buys 1,000 t of other cargo off the carrier: the space follows, up to the limit.
	soon := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	w.ok(w.app(w.hauler, "/carrier/connector/trade", `{"marketId":"3706017536","timestamp":"`+soon+`","commodity":"gold","kind":"buy","count":1000}`))
	op = w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, `{"followGame":true}`))
	card = op["carriers"].([]any)[0].(map[string]any)
	if card["space"] != 22000.0 || card["room"] != 19000.0 || card["spaceCap"] != nil {
		t.Fatalf("carrier following the game = %v", card)
	}

	// A buy order for wine reserves its space for the wine: the room stays. Selling into it
	// moves the room into the hold.
	w.ok(w.app(w.hauler, "/carrier/connector/market", `{"marketId":"3706017536","timestamp":"`+soon+`","items":[{"commodity":"wine","demand":15000,"sellPrice":32000}]}`))
	op = w.ok(w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, ""))
	if got := numbers(target(t, op, "wine")); got != [5]float64{22000, 0, 3000, 0, 19000} {
		t.Fatalf("wine with a buy order = %v", got)
	}
	later := time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339)
	w.ok(w.app(w.hauler, "/carrier/connector/trade", `{"marketId":"3706017536","timestamp":"`+later+`","commodity":"wine","kind":"sell","count":2000}`))
	op = w.ok(w.web(w.owner, http.MethodGet, "/logistics/operations/"+id, ""))
	if got := numbers(target(t, op, "wine")); got != [5]float64{22000, 0, 5000, 0, 17000} {
		t.Fatalf("wine after a sale to the carrier = %v", got)
	}

	// The owner now may move it; leaving loading fixes what was loaded.
	w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"loading"}`))
	if code, _ := w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"sightseeing"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown phase: %d", code)
	}
	op = w.ok(w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"underway"}`))
	if got := numbers(target(t, op, "wine")); got != [5]float64{5000, 0, 5000, 0, 0} {
		t.Fatalf("wine underway = %v", got)
	}
	if room := op["totals"].(map[string]any)["room"]; room != 0.0 {
		t.Fatalf("room underway = %v", room)
	}
	// Unloading at the Peak: a hauler buys from the carrier and sells at the station. The
	// target stays at what was loaded.
	latest := time.Now().UTC().Add(3 * time.Minute).Format(time.RFC3339)
	w.ok(w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"selling"}`))
	w.ok(w.app(w.hauler, "/carrier/connector/trade", `{"marketId":"3706017536","timestamp":"`+latest+`","commodity":"wine","kind":"buy","count":1000}`))
	sale := w.ok(w.app(w.hauler, "/logistics/connector/sale", `{"marketId":"3228342528","timestamp":"`+latest+`","station":"Rackhams Peak","system":"HIP 58832","commodity":"wine","count":720,"sellPrice":262000}`))
	if sale["counted"] != 1.0 {
		t.Fatalf("sale at the Peak = %v", sale)
	}
	op = w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, ""))
	if got := numbers(target(t, op, "wine")); got != [5]float64{5000, 720, 4000, 0, 0} {
		t.Fatalf("wine while selling = %v", got)
	}
	history := op["history"].([]any)
	if len(history) != 4 || history[2].(map[string]any)["by"].(map[string]any)["cmdrName"] != "Hauler" {
		t.Fatalf("history = %v", history)
	}

	// Back to loading: the room counts again.
	op = w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"loading"}`))
	if got := numbers(target(t, op, "wine")); got[4] == 0 || got[0] != got[1]+got[2]+got[4] {
		t.Fatalf("wine back in loading = %v", got)
	}

	// Supply operations have no underway or selling phase.
	supply := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", `{"type":"supply","name":"Fuel for Colonia","targets":[{"commodity":"tritium","required":8000}]}`))
	if supply["phase"] != "loading" || len(supply["phases"].([]any)) != 3 {
		t.Fatalf("supply = %v", supply)
	}
	if code, _ := w.web(w.owner, http.MethodPut, "/logistics/operations/"+supply["id"].(string)+"/phase", `{"phase":"selling"}`); code != http.StatusBadRequest {
		t.Fatalf("supply operation sold: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodPost, "/logistics/operations", `{"type":"piracy","name":"X","targets":[{"commodity":"wine","fill":true}]}`); code != http.StatusBadRequest {
		t.Fatalf("unknown type: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodPost, "/logistics/operations", `{"type":"trade","name":"X","targets":[{"commodity":"wine"}]}`); code != http.StatusBadRequest {
		t.Fatalf("target without amount: %d", code)
	}
	if code, _ := w.web(w.owner, http.MethodPost, "/logistics/operations", `{"type":"event","name":"X","window":{"start":"2026-12-12T18:00:00Z","end":"2026-12-10T18:00:00Z"},"targets":[{"commodity":"wine","fill":true}]}`); code != http.StatusBadRequest {
		t.Fatalf("window ending before it starts: %d", code)
	}
}

func TestCarriersShowWhereTheyAreAndWhatTheyTrade(t *testing.T) {
	w := newWorld(t)
	carrier := w.carrier.String()
	op := w.ok(w.web(w.owner, http.MethodPost, "/logistics/operations", holiday))
	id := op["id"].(string)
	w.ok(w.web(w.owner, http.MethodPut, "/logistics/operations/"+id+"/carriers/"+carrier, ""))

	card := func() map[string]any {
		t.Helper()
		op := w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, ""))
		return op["carriers"].([]any)[0].(map[string]any)
	}
	if c := card(); c["location"] != "Sowiio" || c["jump"] != nil || c["atDestination"] != false || c["space"] != nil || c["dockingAccess"] != "all" {
		t.Fatalf("carrier = %v", c)
	}
	if room := w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, ""))["totals"].(map[string]any); room["roomUnknown"] != true {
		t.Fatalf("totals without a known space = %v", room)
	}

	// The owner schedules the jump to the Peak; until it departs the carrier is still home.
	departs := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Second)
	w.ok(w.app(w.owner, "/carrier/connector/jump", `{"marketId":"3706017536","type":"jump","body":"HIP 58832 A 1","departureTime":"`+departs.Format(time.RFC3339)+`"}`))
	c := card()
	jump, _ := c["jump"].(map[string]any)
	if c["location"] != "Sowiio" || jump == nil || jump["from"] != "Sowiio" || jump["to"] != "HIP 58832 A 1" || jump["departs"] != departs.Format(time.RFC3339) || c["atDestination"] != false {
		t.Fatalf("carrier with a jump = %v", c)
	}

	// After the departure it is at the destination.
	if err := db.DB.Exec("UPDATE carriers SET location_since = ? WHERE id = ?", time.Now().UTC().Add(-time.Minute), w.carrier).Error; err != nil {
		t.Fatal(err)
	}
	if c := card(); c["location"] != "HIP 58832 A 1" || c["jump"] != nil || c["atDestination"] != true {
		t.Fatalf("carrier after the jump = %v", c)
	}

	// Its market: the wine sell order shows, other commodities don't.
	later := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	w.ok(w.app(w.hauler, "/carrier/connector/market", `{"marketId":"3706017536","timestamp":"`+later+`","items":[{"commodity":"wine","buyPrice":30500,"stock":12000},{"commodity":"tritium","demand":500,"sellPrice":50000}]}`))
	c = card()
	orders := c["orders"].([]any)
	if len(orders) != 1 || orders[0].(map[string]any)["commodity"] != "wine" || orders[0].(map[string]any)["stock"] != 12000.0 || orders[0].(map[string]any)["buyPrice"] != 30500.0 || c["marketSeenAt"] == nil {
		t.Fatalf("orders = %v", c)
	}
}
