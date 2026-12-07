package carrier

import (
	"net/http"
	"testing"

	"ruehrstaat-backend/db/entities"
)

func TestConnectorKeepsFuelAndBankUpToDate(t *testing.T) {
	ct := newConnectorTest(t)
	check := func(step string, fuel int, balance, reserve, available int64) *entities.Carrier {
		t.Helper()
		cr := ct.load()
		if cr.FuelLevel != fuel || cr.Balance != balance || cr.ReserveBalance != reserve || cr.AvailableBalance != available {
			t.Fatalf("%s: fuel %d, bank %d / %d / %d", step, cr.FuelLevel, cr.Balance, cr.ReserveBalance, cr.AvailableBalance)
		}
		return cr
	}

	// The owner opens carrier management: hold, fuel and bank at once (from the journal).
	stats := ct.put("stats", `{"marketId":"3706017536","timestamp":"2026-12-07T21:54:52Z","cargo":9654,"capacity":25000,"fuel":650,
		"services":6370,"shipPacks":0,"modulePacks":456,"reserved":120,
		"finance":{"balance":905895432,"reserveBalance":824371245,"availableBalance":81524187}}`)
	if stats["stats"] != outcomeChanged || stats["fuel"] != outcomeChanged || stats["finance"] != outcomeChanged {
		t.Fatalf("stats = %v", stats)
	}
	cr := check("stats", 650, 905895432, 824371245, 81524187)
	if cr.CargoUsed != 9654 || !cr.FuelSince.Equal(at("21:54:52")) || !cr.FinanceSince.Equal(at("21:54:52")) {
		t.Fatalf("stats = cargo %d, times %v %v", cr.CargoUsed, cr.FuelSince, cr.FinanceSince)
	}
	checkSpace := func(step string, cr *entities.Carrier) {
		t.Helper()
		if cr.ServicesSpace == nil || *cr.ServicesSpace != 6370 || cr.ShipPacksSpace == nil || *cr.ShipPacksSpace != 0 ||
			cr.ModulePacksSpace == nil || *cr.ModulePacksSpace != 456 || cr.CargoReserved == nil || *cr.CargoReserved != 120 {
			t.Fatalf("%s: space = %v %v %v %v", step, cr.ServicesSpace, cr.ShipPacksSpace, cr.ModulePacksSpace, cr.CargoReserved)
		}
	}
	checkSpace("stats", cr)

	// Someone donates tritium; a donation from before the stats changes nothing.
	if fuel := ct.put("fuel", `{"marketId":"3706017536","timestamp":"2026-12-07T22:00:00Z","fuel":1000}`); fuel["fuel"] != outcomeChanged {
		t.Fatalf("fuel = %v", fuel)
	}
	if fuel := ct.put("fuel", `{"marketId":"3706017536","timestamp":"2026-12-07T21:50:00Z","fuel":400}`); fuel["fuel"] != outcomeOutdated {
		t.Fatalf("older fuel = %v", fuel)
	}
	check("fuel", 1000, 905895432, 824371245, 81524187)

	// A deposit reports only the new balance: reserve and buy orders stay held back.
	if finance := ct.put("finance", `{"marketId":"3706017536","timestamp":"2026-12-07T22:01:00Z","balance":1000000000}`); finance["finance"] != outcomeChanged {
		t.Fatalf("transfer = %v", finance)
	}
	check("transfer", 1000, 1000000000, 824371245, 175628755)

	// Stats from before the deposit change neither fuel nor bank.
	stats = ct.put("stats", `{"marketId":"3706017536","timestamp":"2026-12-07T21:58:00Z","cargo":9000,"capacity":25000,"fuel":600,
		"finance":{"balance":1,"reserveBalance":1,"availableBalance":0}}`)
	if stats["stats"] != outcomeChanged || stats["fuel"] != outcomeOutdated || stats["finance"] != outcomeOutdated {
		t.Fatalf("older stats = %v", stats)
	}
	check("older stats", 1000, 1000000000, 824371245, 175628755)

	// The finance tab; a carrier in debt has a negative balance.
	if finance := ct.put("finance", `{"marketId":"3706017536","timestamp":"2026-12-07T22:05:00Z","balance":-76791807,"reserveBalance":0,"availableBalance":-76791807}`); finance["finance"] != outcomeChanged {
		t.Fatalf("finance = %v", finance)
	}
	check("finance", 1000, -76791807, 0, -76791807)

	// Stats from an app that predates fuel and bank leave them alone.
	if stats := ct.put("stats", `{"marketId":"3706017536","timestamp":"2026-12-07T22:10:00Z","cargo":8000,"capacity":25000}`); stats["fuel"] != nil || stats["finance"] != nil {
		t.Fatalf("stats without fuel and bank = %v", stats)
	}
	cr = check("old app", 1000, -76791807, 0, -76791807)
	// ...and the rest of the space usage too, while the hold itself moves on.
	if cr.CargoUsed != 8000 {
		t.Fatalf("old app: cargo %d", cr.CargoUsed)
	}
	checkSpace("old app", cr)
}

func TestFirstBankTransferWithoutKnownAvailableBalance(t *testing.T) {
	ct := newConnectorTest(t)
	// Balance and reserve typed in on the website; the available balance was never set.
	ct.exec(`UPDATE carriers SET balance = 500, reserve_balance = 100, available_balance = 0`)
	ct.put("finance", `{"marketId":"3706017536","timestamp":"2026-12-07T22:01:00Z","balance":800}`)
	if cr := ct.load(); cr.Balance != 800 || cr.ReserveBalance != 100 || cr.AvailableBalance != 700 {
		t.Fatalf("bank %d / %d / %d", cr.Balance, cr.ReserveBalance, cr.AvailableBalance)
	}
}

func TestConnectorRejectsImpossibleFuel(t *testing.T) {
	ct := newConnectorTest(t)
	for _, body := range []string{
		`{"marketId":"3706017536","timestamp":"2026-12-07T22:00:00Z","fuel":1001}`,
		`{"marketId":"3706017536","timestamp":"2026-12-07T22:00:00Z"}`,
	} {
		if code := ct.status("fuel", body); code != 400 {
			t.Fatalf("PUT fuel %s = %d", body, code)
		}
	}
	if code := ct.status("finance", `{"marketId":"3706017536","timestamp":"2026-12-07T22:00:00Z"}`); code != 400 {
		t.Fatalf("PUT finance without a balance = %d", code)
	}
}

// The owner keeps the tritium in the hold as reserve fuel: the full carrier carries what the
// ledger holds, and trades keep it current.
func TestTritiumInTheHoldAsReserveFuel(t *testing.T) {
	ct := newConnectorTest(t)
	ct.exec("UPDATE users SET is_admin = true")
	reserve := func() (any, bool) {
		t.Helper()
		body := ct.request(http.MethodGet, "/v1/carrier/"+ct.id.String()+"?full=true", "")
		value, ok := body["fuelReserve"]
		return value, ok
	}

	count := ct.request(http.MethodPut, "/v1/carrier/"+ct.id.String()+"/cargo", `{"items":[{"commodity":"Tritium","count":8192},{"commodity":"steel","count":1144}],"wholeHold":true,"tritiumReserve":true}`)
	if count["tritiumReserve"] != true {
		t.Fatalf("count answer: %v", count)
	}
	if value, ok := reserve(); !ok || value != float64(8192) {
		t.Fatalf("counted: fuelReserve %v (%v)", value, ok)
	}

	// Recounting some commodities leaves the setting alone.
	ct.request(http.MethodPut, "/v1/carrier/"+ct.id.String()+"/cargo", `{"items":[{"commodity":"tritium","count":7900}],"wholeHold":false}`)
	if value, _ := reserve(); value != float64(7900) {
		t.Fatalf("recounted: fuelReserve %v", value)
	}

	// Without the setting the depot stands alone.
	ct.request(http.MethodPut, "/v1/carrier/"+ct.id.String()+"/cargo", `{"items":[],"wholeHold":false,"tritiumReserve":false}`)
	if value, ok := reserve(); ok {
		t.Fatalf("off: fuelReserve %v", value)
	}
	if ct.load().TritiumReserve {
		t.Fatal("off: still stored as reserve")
	}

	// On with an empty hold: 0 t, so the page still shows the reserve is kept.
	ct.request(http.MethodPut, "/v1/carrier/"+ct.id.String()+"/cargo", `{"items":[],"wholeHold":true,"tritiumReserve":true}`)
	if value, ok := reserve(); !ok || value != float64(0) {
		t.Fatalf("empty: fuelReserve %v (%v)", value, ok)
	}
}
