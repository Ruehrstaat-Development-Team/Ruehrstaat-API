package serialize

import (
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/commodity"

	"github.com/gin-gonic/gin"
)

type CarrierSerializer struct {
	// Whether to include the full user object (true) or just specific fields
	Full    bool `json:"full"`
	Limited bool `json:"limited"`
	// Whether to include the commodity market (single carriers only: it is long).
	Market bool `json:"market"`
}

func (s *CarrierSerializer) Serialize(carrier entities.Carrier) interface{} {
	obj := &JsonObj{
		"id":              carrier.ID,
		"marketId":        carrier.MarketID,
		"name":            carrier.Name,
		"callsign":        carrier.Callsign,
		"currentLocation": carrier.CurrentLocation,
		"dockingAccess":   carrier.DockingAccess,
		"services":        DoArray[entities.CarrierService](&CarrierServiceSerializer{}, carrier.Services),
		"category":        carrier.Category,
	}

	if carrier.Owner != nil {
		obj.Add("owner", carrier.Owner.CmdrName)
		if !s.Limited {
			obj.Add("ownerId", carrier.Owner.ID)
			if carrier.Owner.DiscordId != nil {
				obj.Add("ownerDiscordId", carrier.Owner.DiscordId)
			}
		}
	}

	if s.Market && carrier.MarketSince != nil {
		orders := make(entities.CarrierMarketOrders, 0, len(carrier.MarketOrders))
		for _, order := range carrier.MarketOrders {
			// The stored name is in the language of whoever opened the market last; the list
			// gives the same English name every time.
			if known, ok := commodity.Lookup(order.Commodity); ok {
				order.Name, order.Category = known.Name, known.Category
			}
			orders = append(orders, order)
		}
		obj.Add("market", &JsonObj{
			// Journal times: when a commander last opened the market, and of the latest trade
			// counted since then.
			"seenAt":    carrier.MarketSince,
			"updatedAt": carrier.MarketUpdated,
			"orders":    orders,
		})
	}

	if s.Full {
		obj.Add("fuelLevel", carrier.FuelLevel)
		// The tritium in the hold, when the owner keeps it as reserve fuel.
		if carrier.FuelReserve != nil {
			obj.Add("fuelReserve", *carrier.FuelReserve)
		}
		obj.Add("cargoSpace", carrier.CargoSpace)
		obj.Add("cargoUsed", carrier.CargoUsed)
		obj.Add("balance", carrier.Balance)
		obj.Add("reserveBalance", carrier.ReserveBalance)
		obj.Add("availableBalance", carrier.AvailableBalance)
		// How the capacity is used besides cargo, once the owner's app reported it.
		for key, space := range map[string]*int{"servicesSpace": carrier.ServicesSpace, "shipPacksSpace": carrier.ShipPacksSpace, "modulePacksSpace": carrier.ModulePacksSpace, "cargoReserved": carrier.CargoReserved} {
			if space != nil {
				obj.Add(key, *space)
			}
		}
		// Journal times of the values, when a commander's app reported them.
		if carrier.CargoSince != nil {
			obj.Add("cargoSince", carrier.CargoSince)
		}
		if carrier.FuelSince != nil {
			obj.Add("fuelSince", carrier.FuelSince)
		}
		if carrier.FinanceSince != nil {
			obj.Add("financeSince", carrier.FinanceSince)
		}
	}

	return obj
}

func (s *CarrierSerializer) ParseFlags(c *gin.Context) *CarrierSerializer {
	s.Full = c.Query("full") == "true"
	return s
}

type CarrierServiceSerializer struct {
}

func (s *CarrierServiceSerializer) Serialize(service entities.CarrierService) interface{} {
	obj := &JsonObj{
		"name":    service.Name,
		"label":   service.Label,
		"odyssey": service.OdysseyOnly,
	}
	return obj
}

func (s *CarrierServiceSerializer) ParseFlags(c *gin.Context) *CarrierServiceSerializer {
	return s
}

type CarriersByCategorySerializer struct {
	Full    bool `json:"full"`
	Limited bool `json:"limited"`
}

func (s *CarriersByCategorySerializer) Serialize(category entities.CarriersByCategory) interface{} {
	obj := &JsonObj{
		"category": category.Category,
		"carriers": DoArray[entities.Carrier](&CarrierSerializer{Limited: s.Limited, Full: s.Full}, category.Carriers.([]entities.Carrier)),
	}
	return obj
}
func (s *CarriersByCategorySerializer) ParseFlags(c *gin.Context) *CarriersByCategorySerializer {
	s.Full = c.Query("full") == "true"
	s.Limited = c.Query("limited") == "true"
	return s
}
