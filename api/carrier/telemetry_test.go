package carrier

import (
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
