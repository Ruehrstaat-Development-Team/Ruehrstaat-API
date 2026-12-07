package entities

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// CarrierMarketOrder is one commodity on a carrier's market, as a commander's journal last
// showed it. The owner sets sell orders (the carrier sells Stock at BuyPrice) and buy orders
// (it buys Demand at SellPrice); prices are what a visiting commander pays or gets.
type CarrierMarketOrder struct {
	// Journal symbol in lower case ("steel"), the same in Market.json and MarketBuy/MarketSell.
	Commodity string `json:"commodity"`
	// Name and category as the game showed them to the commander who saw the market, so in
	// their game's language.
	Name      string `json:"name"`
	Category  string `json:"category"`
	Stock     int64  `json:"stock"`
	BuyPrice  int64  `json:"buyPrice"`
	Demand    int64  `json:"demand"`
	SellPrice int64  `json:"sellPrice"`
}

// CarrierMarketOrders is stored as a JSON array. Nil means the market was never seen.
type CarrierMarketOrders []CarrierMarketOrder

func (o CarrierMarketOrders) Value() (driver.Value, error) {
	if o == nil {
		return nil, nil
	}
	data, err := json.Marshal([]CarrierMarketOrder(o))
	return string(data), err
}

func (o *CarrierMarketOrders) Scan(value any) error {
	switch data := value.(type) {
	case nil:
		*o = nil
		return nil
	case []byte:
		return json.Unmarshal(data, o)
	case string:
		return json.Unmarshal([]byte(data), o)
	default:
		return fmt.Errorf("carrier market orders: unexpected %T", value)
	}
}
