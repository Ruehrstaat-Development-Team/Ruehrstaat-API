package carrier

import (
	"slices"
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/lib/pq"
)

func at(clock string) time.Time {
	t, err := time.Parse(time.RFC3339, "2026-12-07T"+clock+"Z")
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }

func carrierAt(location string, since *time.Time, history ...string) *entities.Carrier {
	return &entities.Carrier{CurrentLocation: location, LocationSince: since, LocationHistory: pq.StringArray(history)}
}

func TestSeeLocation(t *testing.T) {
	tests := []struct {
		name        string
		carrier     *entities.Carrier
		when        time.Time
		system      string
		body        string
		want        string
		wantAt      string
		wantHistory []string
	}{
		{"another system", carrierAt("Sol", nil), at("17:02:07"), "Sowiio", "", outcomeChanged, "Sowiio", []string{"Sol"}},
		{"another system with body", carrierAt("Sol", nil), at("17:02:07"), "Sowiio", "Sowiio ABC 1", outcomeChanged, "Sowiio ABC 1", []string{"Sol"}},
		{"same system, no body", carrierAt("Sowiio ABC 1", nil), at("17:02:07"), "Sowiio", "", outcomeUnchanged, "Sowiio ABC 1", nil},
		{"same system, other case", carrierAt("sowiio", nil), at("17:02:07"), "Sowiio", "", outcomeUnchanged, "sowiio", nil},
		{"same body", carrierAt("Sowiio ABC 1", nil), at("17:02:07"), "Sowiio", "sowiio abc 1", outcomeUnchanged, "Sowiio ABC 1", nil},
		{"body becomes known", carrierAt("Sowiio", nil), at("17:02:07"), "Sowiio", "Sowiio ABC 1", outcomeChanged, "Sowiio ABC 1", nil},
		{"jumped within the system", carrierAt("Sowiio ABC 1", nil), at("17:02:07"), "Sowiio", "Sowiio A 2", outcomeChanged, "Sowiio A 2", []string{"Sowiio ABC 1"}},
		{"system name is a prefix of another", carrierAt("Col 285 Sector AB-C", nil), at("17:02:07"), "Col 28", "", outcomeChanged, "Col 28", []string{"Col 285 Sector AB-C"}},
		{"empty location is not kept", carrierAt("", nil), at("17:02:07"), "Sowiio", "", outcomeChanged, "Sowiio", nil},
		{"seen before the known time", carrierAt("Sol", ptr(at("17:10:00"))), at("17:02:07"), "Sowiio", "", outcomeOutdated, "Sol", nil},
		{"seen at the known time", carrierAt("Sol", ptr(at("17:02:07"))), at("17:02:07"), "Sowiio", "", outcomeChanged, "Sowiio", []string{"Sol"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.carrier.LocationSince
			got := seeLocation(tt.carrier, tt.when, tt.system, tt.body)
			if got != tt.want {
				t.Fatalf("outcome = %q, want %q", got, tt.want)
			}
			if tt.carrier.CurrentLocation != tt.wantAt {
				t.Fatalf("location = %q, want %q", tt.carrier.CurrentLocation, tt.wantAt)
			}
			if !slices.Equal([]string(tt.carrier.LocationHistory), tt.wantHistory) && !(len(tt.carrier.LocationHistory) == 0 && len(tt.wantHistory) == 0) {
				t.Fatalf("history = %q, want %q", tt.carrier.LocationHistory, tt.wantHistory)
			}
			wantSince := tt.when
			if got == outcomeOutdated {
				wantSince = *before
			}
			if tt.carrier.LocationSince == nil || !tt.carrier.LocationSince.Equal(wantSince) {
				t.Fatalf("since = %v, want %v", tt.carrier.LocationSince, wantSince)
			}
		})
	}
}

func withServices(names ...string) *entities.Carrier {
	cr := &entities.Carrier{}
	for _, name := range names {
		cr.Services = append(cr.Services, entities.CarrierServices[name])
	}
	return cr
}

// The StationServices of the Docked event at RST Vanguard (J9L-T5W) on 2026-12-07.
var vanguardDocked = []string{"dock", "autodock", "commodities", "contacts", "exploration", "outfitting", "crewlounge", "rearm", "refuel", "repair", "shipyard", "engineer", "flightcontroller", "stationoperations", "stationMenu", "carriermanagement", "carrierfuel", "livery", "voucherredemption", "socialspace", "bartender", "vistagenomics", "pioneersupplies"}

func TestSeeServices(t *testing.T) {
	t.Run("the journal's names, only carrier services", func(t *testing.T) {
		cr := withServices()
		if got := seeServices(cr, at("17:02:07"), vanguardDocked); got != outcomeChanged {
			t.Fatalf("outcome = %q", got)
		}
		want := []string{"Commodities", "Exploration", "Outfitting", "Rearm", "Refuel", "Repair", "Shipyard", "VoucherRedemption", "Bartender", "VistaGenomics", "PioneerSupplies"}
		if got := serviceNames(cr); !slices.Equal(got, want) {
			t.Fatalf("services = %q, want %q", got, want)
		}
		if cr.ServicesSince == nil || !cr.ServicesSince.Equal(at("17:02:07")) {
			t.Fatalf("since = %v", cr.ServicesSince)
		}
	})

	t.Run("same services in another order", func(t *testing.T) {
		cr := withServices("Commodities", "Outfitting", "Rearm", "VoucherRedemption", "Refuel", "Repair", "Shipyard", "Exploration", "Bartender", "PioneerSupplies", "VistaGenomics")
		before := serviceNames(cr)
		if got := seeServices(cr, at("17:02:07"), vanguardDocked); got != outcomeUnchanged {
			t.Fatalf("outcome = %q", got)
		}
		if got := serviceNames(cr); !slices.Equal(got, before) {
			t.Fatalf("services = %q, want the old order %q", got, before)
		}
	})

	t.Run("removed and added keep the old order first", func(t *testing.T) {
		cr := withServices("Shipyard", "BlackMarket", "Commodities")
		if got := seeServices(cr, at("17:02:07"), []string{"dock", "refuel", "commodities", "shipyard"}); got != outcomeChanged {
			t.Fatalf("outcome = %q", got)
		}
		if got, want := serviceNames(cr), []string{"Shipyard", "Commodities", "Refuel"}; !slices.Equal(got, want) {
			t.Fatalf("services = %q, want %q", got, want)
		}
	})

	t.Run("older than what is known", func(t *testing.T) {
		cr := withServices("Shipyard")
		cr.ServicesSince = ptr(at("17:10:00"))
		if got := seeServices(cr, at("17:02:07"), vanguardDocked); got != outcomeOutdated {
			t.Fatalf("outcome = %q", got)
		}
		if got := serviceNames(cr); !slices.Equal(got, []string{"Shipyard"}) {
			t.Fatalf("services = %q", got)
		}
	})
}

func TestScheduledJumpIsNotUndoneBySightings(t *testing.T) {
	cr := carrierAt("Sowiio ABC 1", nil)

	// Scheduled at 18:00, departs 18:15.
	if got := scheduleJump(cr, at("18:15:10"), "HIP 34138 2 g"); got != outcomeChanged {
		t.Fatalf("schedule = %q", got)
	}
	// Someone docks while the carrier waits for departure: it is still in Sowiio.
	if got := seeLocation(cr, at("18:05:00"), "Sowiio", "Sowiio ABC 1"); got != outcomeOutdated {
		t.Fatalf("sighting before departure = %q", got)
	}
	if cr.CurrentLocation != "HIP 34138 2 g" {
		t.Fatalf("location = %q", cr.CurrentLocation)
	}
	// After the jump a passenger sees it arrive.
	if got := seeLocation(cr, at("18:19:40"), "HIP 34138", "HIP 34138 2 g"); got != outcomeUnchanged {
		t.Fatalf("arrival = %q", got)
	}
	if want := []string{"Sowiio ABC 1"}; !slices.Equal([]string(cr.LocationHistory), want) {
		t.Fatalf("history = %q, want %q", cr.LocationHistory, want)
	}
}

func TestLateJumpRequestAfterArrivalIsOutdated(t *testing.T) {
	// A passenger reported the arrival before the owner's app sent the request.
	cr := carrierAt("Sowiio", nil)
	seeLocation(cr, at("18:19:40"), "HIP 34138", "HIP 34138 2 g")
	if got := scheduleJump(cr, at("18:15:10"), "HIP 34138 2 g"); got != outcomeOutdated {
		t.Fatalf("schedule = %q", got)
	}
	if want := []string{"Sowiio"}; !slices.Equal([]string(cr.LocationHistory), want) {
		t.Fatalf("history = %q, want %q", cr.LocationHistory, want)
	}
}

func TestCancelJump(t *testing.T) {
	now := at("18:10:00")

	t.Run("before departure", func(t *testing.T) {
		cr := carrierAt("Sowiio", nil)
		scheduleJump(cr, at("18:15:10"), "Sol")
		if got := cancelJump(cr, ptr(at("18:05:00")), now); got != outcomeChanged {
			t.Fatalf("cancel = %q", got)
		}
		if cr.CurrentLocation != "Sowiio" || len(cr.LocationHistory) != 0 || !cr.LocationSince.Equal(at("18:05:00")) {
			t.Fatalf("carrier = %q %q %v", cr.CurrentLocation, cr.LocationHistory, cr.LocationSince)
		}
	})

	t.Run("nothing pending", func(t *testing.T) {
		cr := carrierAt("Sol", ptr(at("17:00:00")), "Sowiio")
		if got := cancelJump(cr, ptr(at("18:05:00")), now); got != outcomeUnchanged {
			t.Fatalf("cancel = %q", got)
		}
		if cr.CurrentLocation != "Sol" {
			t.Fatalf("location = %q", cr.CurrentLocation)
		}
	})

	t.Run("without a time, as older connectors send it", func(t *testing.T) {
		cr := carrierAt("Sol", ptr(at("17:00:00")), "Sowiio")
		if got := cancelJump(cr, nil, now); got != outcomeChanged {
			t.Fatalf("cancel = %q", got)
		}
		if cr.CurrentLocation != "Sowiio" || !cr.LocationSince.Equal(now) {
			t.Fatalf("carrier = %q %v", cr.CurrentLocation, cr.LocationSince)
		}
	})
}

func TestJournalTime(t *testing.T) {
	now := at("18:00:00")
	if got := journalTime(nil, now, maxClockSkew); !got.Equal(now) {
		t.Fatalf("missing = %v", got)
	}
	if got := journalTime(ptr(at("18:04:00")), now, maxClockSkew); !got.Equal(at("18:04:00")) {
		t.Fatalf("small skew = %v", got)
	}
	if got := journalTime(ptr(at("19:00:00")), now, maxClockSkew); !got.Equal(now) {
		t.Fatalf("far ahead = %v", got)
	}
	if got := journalTime(ptr(at("18:15:10")), now, maxDepartureAhead); !got.Equal(at("18:15:10")) {
		t.Fatalf("departure = %v", got)
	}
}

func TestWebsiteEditsStampTheJournalTimes(t *testing.T) {
	now := at("18:00:00")
	cr := withServices("Shipyard")
	cr.CurrentLocation = "Sol"

	before := journalState(cr)
	cr.Name = "Renamed"
	before.stampEdits(cr, now)
	if cr.LocationSince != nil || cr.ServicesSince != nil {
		t.Fatalf("a rename stamped %v %v", cr.LocationSince, cr.ServicesSince)
	}

	before = journalState(cr)
	cr.CurrentLocation = "Sowiio"
	cr.Services = append(cr.Services, entities.CarrierServices["Refuel"])
	before.stampEdits(cr, now)
	if cr.LocationSince == nil || !cr.LocationSince.Equal(now) || cr.ServicesSince == nil || !cr.ServicesSince.Equal(now) {
		t.Fatalf("stamps = %v %v", cr.LocationSince, cr.ServicesSince)
	}
}

func vanguardMarket() entities.CarrierMarketOrders {
	return entities.CarrierMarketOrders{
		{Commodity: "water", Name: "Water", Category: "Chemicals", BuyPrice: 260},
		{Commodity: "steel", Name: "Steel", Category: "Metals", Stock: 1144, BuyPrice: 4179},
		{Commodity: "tritium", Name: "Tritium", Category: "Chemicals", Demand: 1000, SellPrice: 51294},
	}
}

func TestSeeMarket(t *testing.T) {
	cr := &entities.Carrier{}
	if got := seeMarket(cr, at("17:02:23"), vanguardMarket()); got != outcomeChanged {
		t.Fatalf("first market = %q", got)
	}
	if !cr.MarketSince.Equal(at("17:02:23")) || !cr.MarketUpdated.Equal(at("17:02:23")) || len(cr.MarketOrders) != 3 {
		t.Fatalf("carrier = %v %v %v", cr.MarketSince, cr.MarketUpdated, cr.MarketOrders)
	}
	if got := seeMarket(cr, at("17:10:00"), vanguardMarket()); got != outcomeUnchanged {
		t.Fatalf("same market = %q", got)
	}
	if got := seeMarket(cr, at("17:05:00"), entities.CarrierMarketOrders{}); got != outcomeOutdated {
		t.Fatalf("older market = %q", got)
	}
	if got := seeMarket(cr, at("17:20:00"), entities.CarrierMarketOrders{}); got != outcomeChanged || len(cr.MarketOrders) != 0 {
		t.Fatalf("emptied market = %q %v", got, cr.MarketOrders)
	}
}

func TestTradeAtMarket(t *testing.T) {
	if got := tradeAtMarket(&entities.Carrier{}, at("17:05:00"), "steel", true, 10); got != outcomeUnchanged {
		t.Fatalf("no market = %q", got)
	}

	cr := &entities.Carrier{}
	seeMarket(cr, at("17:02:23"), vanguardMarket())
	stock := func(commodity string) (int64, int64) {
		for _, order := range cr.MarketOrders {
			if order.Commodity == commodity {
				return order.Stock, order.Demand
			}
		}
		return -1, -1
	}

	if got := tradeAtMarket(cr, at("17:02:23"), "steel", true, 100); got != outcomeOutdated {
		t.Fatalf("trade at the market's own time = %q", got)
	}
	if got := tradeAtMarket(cr, at("17:05:00"), "Steel", true, 720); got != outcomeChanged {
		t.Fatalf("buy = %q", got)
	}
	if s, _ := stock("steel"); s != 424 {
		t.Fatalf("steel stock = %d, want 424", s)
	}
	if got := tradeAtMarket(cr, at("17:06:00"), "steel", true, 1000); got != outcomeChanged {
		t.Fatalf("buy more than known = %q", got)
	}
	if s, _ := stock("steel"); s != 0 {
		t.Fatalf("steel stock = %d, want 0", s)
	}
	if got := tradeAtMarket(cr, at("17:07:00"), "tritium", false, 250); got != outcomeChanged {
		t.Fatalf("sell = %q", got)
	}
	if _, d := stock("tritium"); d != 750 {
		t.Fatalf("tritium demand = %d, want 750", d)
	}
	if got := tradeAtMarket(cr, at("17:08:00"), "water", false, 5); got != outcomeUnchanged {
		t.Fatalf("sell without a buy order = %q", got)
	}
	if got := tradeAtMarket(cr, at("17:09:00"), "gold", true, 5); got != outcomeUnchanged {
		t.Fatalf("unknown commodity = %q", got)
	}
	if !cr.MarketUpdated.Equal(at("17:07:00")) || !cr.MarketSince.Equal(at("17:02:23")) {
		t.Fatalf("times = %v %v", cr.MarketSince, cr.MarketUpdated)
	}
}
