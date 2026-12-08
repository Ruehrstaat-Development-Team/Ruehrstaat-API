package logistics

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
)

func TestSalesCountOnlyAtTheDestination(t *testing.T) {
	w := newWorld(t)
	op := w.ok(w.web(w.hauler, http.MethodPost, "/logistics/operations", holiday))
	id := op["id"].(string)
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(d).Truncate(time.Second).Format(time.RFC3339) }
	sell := func(s session, body string) float64 {
		t.Helper()
		return w.ok(w.app(s, "/logistics/connector/sale", body))["counted"].(float64)
	}
	stored := func() int64 {
		t.Helper()
		var n int64
		if err := db.DB.Model(&entities.LogisticsSale{}).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	peak := func(when, station string, count int) string {
		return `{"marketId":"3228342528","timestamp":"` + when + `","station":"` + station + `","system":"HIP 58832","commodity":"wine","count":` + strconv.Itoa(count) + `,"sellPrice":262000}`
	}

	// While planning nothing counts yet.
	if n := sell(w.hauler, peak(at(time.Minute), "Rackham's Peak", 100)); n != 0 {
		t.Fatalf("sale while planning counted %v", n)
	}
	w.ok(w.web(w.hauler, http.MethodPut, "/logistics/operations/"+id+"/phase", `{"phase":"loading"}`))

	// Dropped: someone who hasn't joined, a sale from before joining, another commodity,
	// another station, and a carrier's market.
	for name, c := range map[string]struct {
		who  session
		body string
	}{
		"not joined":      {w.owner, peak(at(time.Minute), "Rackham's Peak", 100)},
		"before joining":  {w.hauler, peak(at(-time.Hour), "Rackham's Peak", 100)},
		"other commodity": {w.hauler, `{"marketId":"3228342528","timestamp":"` + at(time.Minute) + `","station":"Rackham's Peak","system":"HIP 58832","commodity":"gold","count":10,"sellPrice":9000}`},
		"other station":   {w.hauler, `{"marketId":"128666762","timestamp":"` + at(time.Minute) + `","station":"Jameson Memorial","system":"Shinrarta Dezhra","commodity":"wine","count":10,"sellPrice":300}`},
		"at a carrier":    {w.hauler, `{"marketId":"3706017536","timestamp":"` + at(time.Minute) + `","station":"J9L-T5W","system":"HIP 58832","commodity":"wine","count":10,"sellPrice":300}`},
	} {
		if n := sell(c.who, c.body); n != 0 {
			t.Fatalf("%s: counted %v", name, n)
		}
	}
	if n := stored(); n != 0 {
		t.Fatalf("dropped sales were stored: %d", n)
	}
	if op := w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, "")); op["destinationSeen"] != false {
		t.Fatalf("destination seen before any sale there: %v", op["destinationSeen"])
	}

	// The name matches whatever the apostrophe; the market is remembered from then on.
	if n := sell(w.hauler, peak(at(2*time.Minute), "Rackham’s Peak", 720)); n != 1 {
		t.Fatalf("sale at the Peak counted %v", n)
	}
	if n := sell(w.hauler, peak(at(2*time.Minute), "Rackham’s Peak", 720)); n != 0 {
		t.Fatalf("a resent sale counted again: %v", n)
	}
	if n := sell(w.hauler, peak(at(3*time.Minute), "", 280)); n != 1 {
		t.Fatalf("sale at the remembered market counted %v", n)
	}
	op = w.ok(w.web(w.hauler, http.MethodGet, "/logistics/operations/"+id, ""))
	wine := target(t, op, "wine")
	hauler := op["participants"].([]any)[0].(map[string]any)
	if wine["delivered"] != 1000.0 || hauler["sold"] != 1000.0 || hauler["credits"] != 262000000.0 || op["totals"].(map[string]any)["credits"] != 262000000.0 || op["destinationSeen"] != true {
		t.Fatalf("after two sales: wine = %v, hauler = %v, op = %v", wine, hauler, op)
	}

	// Another destination forgets the market; deleting the operation drops its sales.
	op = w.ok(w.web(w.hauler, http.MethodPatch, "/logistics/operations/"+id, `{"station":"Ehrlich City"}`))
	if op["destinationSeen"] != false {
		t.Fatalf("destination still seen after it changed")
	}
	w.ok(w.web(w.hauler, http.MethodDelete, "/logistics/operations/"+id, ""))
	if n := stored(); n != 0 {
		t.Fatalf("sales of a deleted operation stayed: %d", n)
	}
}
