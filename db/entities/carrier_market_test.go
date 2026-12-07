package entities

import (
	"slices"
	"testing"
)

func TestCarrierMarketOrdersColumn(t *testing.T) {
	var none CarrierMarketOrders
	if value, err := none.Value(); value != nil || err != nil {
		t.Fatalf("nil orders = %v, %v; want NULL", value, err)
	}

	orders := CarrierMarketOrders{{Commodity: "steel", Name: "Steel", Category: "Metals", Stock: 1144, BuyPrice: 4179}}
	value, err := orders.Value()
	if err != nil {
		t.Fatal(err)
	}
	var back CarrierMarketOrders
	if err := back.Scan([]byte(value.(string))); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(back, orders) {
		t.Fatalf("round trip = %+v", back)
	}

	if err := back.Scan(nil); err != nil || back != nil {
		t.Fatalf("NULL = %v, %v", back, err)
	}
	if err := back.Scan("[]"); err != nil || back == nil || len(back) != 0 {
		t.Fatalf("empty market = %#v, %v; want an empty, non-nil list", back, err)
	}
}
