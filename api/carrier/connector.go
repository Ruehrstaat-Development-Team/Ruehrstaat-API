package carrier

import (
	"slices"
	"strings"
	"time"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/carrier"
	"ruehrstaat-backend/services/commodity"
	"ruehrstaat-backend/services/logistics"
	"ruehrstaat-backend/services/timetable"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The connector endpoints take what a commander's journal says about a carrier. Every journal
// time they take is UTC in RFC 3339, as the journal writes it.

const (
	CarrierJumpTypePlotted   = "jump"
	CarrierJumpTypeCancelled = "cancel"
)

// The columns each kind of connector write changes. A write saves only its own columns, so
// writes that arrive together don't overwrite each other's fields.
var (
	locationColumns = []string{"CurrentLocation", "LocationHistory", "LocationSince"}
	servicesColumns = []string{"ServiceNames", "ServicesSince"}
	accessColumns   = []string{"DockingAccess", "AllowNotorious"}
	marketColumns   = []string{"MarketOrders", "MarketSince", "MarketUpdated"}
)

type carrierJumpDto struct {
	MarketID string `json:"marketId" binding:"required"`
	Type     string `json:"type" binding:"required"`
	Body     string `json:"body" binding:"max=255"`
	// Optional, for "jump": the target system and its id64 (CarrierJumpRequest.SystemName and
	// SystemAddress); timetables match their stops by them.
	System        string `json:"system" binding:"max=255"`
	SystemAddress int64  `json:"systemAddress"`
	// Optional, for "jump": when the carrier departs (CarrierJumpRequest.DepartureTime).
	DepartureTime *time.Time `json:"departureTime"`
	// Optional: for "jump" when it was plotted (the journal line's time), for "cancel" when
	// the jump was cancelled.
	Timestamp *time.Time `json:"timestamp"`
}

func carrierJump(c *gin.Context) {
	// check dto
	dto := carrierJumpDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	// check if type is valid
	if dto.Type != CarrierJumpTypePlotted && dto.Type != CarrierJumpTypeCancelled {
		errors.ReturnWithError(c, carrier.ErrBadRequest)
		return
	}
	if dto.Type == CarrierJumpTypePlotted && dto.Body == "" {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	// "jump": the carrier is at the target from its departure on, the old location goes to the
	// history. "cancel": back to the last location in the history. Either moves the carrier's
	// timetable, and a jump's countdown is a sample for predicting jump times.
	now := time.Now()
	var outcome string
	ok = writeCarrierTx(c, cr.ID, func(tx *gorm.DB, cr *entities.Carrier) ([]string, error) {
		var err error
		if dto.Type == CarrierJumpTypePlotted {
			departs := journalTime(dto.DepartureTime, now, maxDepartureAhead)
			outcome = scheduleJump(cr, departs, dto.Body)
			jump := timetable.Jump{System: dto.System, SystemAddress: dto.SystemAddress, Body: dto.Body, DepartsAt: departs}
			if dto.Timestamp != nil && dto.DepartureTime != nil && !dto.DepartureTime.After(now.Add(maxDepartureAhead)) {
				requested := journalTime(dto.Timestamp, now, maxClockSkew)
				jump.RequestedAt = &requested
			}
			if outcome == outcomeChanged {
				_, err = timetable.ApplyJump(tx, cr.ID, jump, now)
			} else if jump.RequestedAt != nil {
				_, _, err = timetable.RecordJump(tx, cr.ID, *jump.RequestedAt, departs)
			}
		} else {
			outcome = cancelJump(cr, dto.Timestamp, now)
			if outcome == outcomeChanged && cr.LocationSince != nil {
				_, err = timetable.ApplyCancel(tx, cr.ID, *cr.LocationSince, now)
			}
		}
		return columnsIf(outcome == outcomeChanged, locationColumns), err
	})
	if ok {
		if outcome == outcomeChanged {
			timetable.NotifyCarrier(c.Request.Context(), db.DB, cr.ID)
		}
		c.JSON(200, gin.H{"success": true, "location": outcome})
	}
}

type carrierSeenDto struct {
	MarketID string `json:"marketId" binding:"required"`
	// When the journal saw the carrier.
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	System    string     `json:"system" binding:"required,max=255"`
	// Optional: the body the carrier is parked at, when the event names it.
	Body string `json:"body" binding:"max=255"`
	// Optional: the station services as the journal lists them while docked
	// (Docked.StationServices). Leave it out when the event has none.
	Services *[]string `json:"services" binding:"omitempty,max=100,dive,max=64"`
}

// PUT /carrier/connector/seen: a journal saw the carrier (Docked, Location or CarrierJump
// while docked on it, or CarrierLocation). Updates where it is and, when given, its services.
// Updates older than what is known already change nothing.
func carrierSeen(c *gin.Context) {
	dto := carrierSeenDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	now := time.Now()
	at := journalTime(dto.Timestamp, now, maxClockSkew)
	result := gin.H{"success": true}
	var location string
	ok = writeCarrierTx(c, cr.ID, func(tx *gorm.DB, cr *entities.Carrier) ([]string, error) {
		// Saved even when nothing changed: the journal times move on.
		var columns []string
		location = seeLocation(cr, at, dto.System, dto.Body)
		result["location"] = location
		columns = append(columns, columnsIf(location != outcomeOutdated, locationColumns)...)
		if dto.Services != nil {
			services := seeServices(cr, at, *dto.Services)
			result["services"] = services
			columns = append(columns, columnsIf(services != outcomeOutdated, servicesColumns)...)
		}
		// Seen further along its timetable than the jumps on record.
		var err error
		if location == outcomeChanged {
			_, err = timetable.ApplySighting(tx, cr.ID, dto.System, at, now)
		}
		return columns, err
	})
	if ok {
		if location == outcomeChanged {
			timetable.NotifyCarrier(c.Request.Context(), db.DB, cr.ID)
		}
		c.JSON(200, result)
	}
}

type carrierDockingAccessDto struct {
	MarketID string `json:"marketId" binding:"required"`
	Access   string `json:"access" binding:"required"`
	// Optional: left unchanged when missing (older connectors don't send it).
	AllowNotorious *bool `json:"allowNotorious"`
}

func updateCarrierDockingAccess(c *gin.Context) {
	// check dto
	dto := carrierDockingAccessDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if err := (&entities.Carrier{}).SetDockingAccess(dto.Access); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	ok = writeCarrier(c, cr.ID, func(cr *entities.Carrier) []string {
		_ = cr.SetDockingAccess(dto.Access) // checked above
		if dto.AllowNotorious != nil {
			cr.AllowNotorious = *dto.AllowNotorious
		}
		return accessColumns
	})
	if ok {
		c.JSON(200, gin.H{"success": true})
	}
}

type carrierServiceDto struct {
	MarketID  string `json:"marketId" binding:"required"`
	Operation string `json:"operation" binding:"required"` // can be "activate", "deactivate", "pause" or "resume"
	Service   string `json:"service" binding:"required"`   // ED Journal name of the service
	// Optional: when the journal wrote it. Sightings of the carrier from before then don't
	// undo the change.
	Timestamp *time.Time `json:"timestamp"`
}

func updateCarrierService(c *gin.Context) {
	// check dto
	dto := carrierServiceDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	service, exists := entities.CarrierServices[dto.Service]
	if !exists {
		errors.ReturnWithError(c, carrier.ErrBadRequest)
		return
	}
	var add bool
	switch dto.Operation {
	case "activate", "resume":
		add = true
	case "deactivate", "pause":
	default:
		errors.ReturnWithError(c, carrier.ErrBadRequest)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	var outcome string
	ok = writeCarrier(c, cr.ID, func(cr *entities.Carrier) []string {
		if isOutdated(at, cr.ServicesSince) {
			// The carrier was seen docked after this: its services then are newer.
			outcome = outcomeOutdated
			return nil
		}
		outcome = outcomeUnchanged
		if add != cr.HasService(service) {
			outcome = outcomeChanged
		}
		if add {
			cr.AddService(service)
		} else {
			cr.RemoveService(service)
		}
		cr.ServicesSince = &at
		return servicesColumns
	})
	if ok {
		c.JSON(200, gin.H{"success": true, "services": outcome})
	}
}

type carrierMarketItemDto struct {
	// Frontier's commodity id, used to add commodities the list doesn't know yet.
	ID int64 `json:"id" binding:"min=0"`
	// Journal symbol, as Market.json names it without "$" and "_name;" ("steel").
	Commodity string `json:"commodity" binding:"required,max=64"`
	Name      string `json:"name" binding:"max=128"`
	Category  string `json:"category" binding:"max=128"`
	BuyPrice  int64  `json:"buyPrice" binding:"min=0"`
	SellPrice int64  `json:"sellPrice" binding:"min=0"`
	Stock     int64  `json:"stock" binding:"min=0"`
	Demand    int64  `json:"demand" binding:"min=0"`
}

type carrierMarketDto struct {
	MarketID string `json:"marketId" binding:"required"`
	// When the market was opened (the Market event).
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	// Every commodity of Market.json; an empty list is a market without orders.
	Items []carrierMarketItemDto `json:"items" binding:"required,max=500,dive"`
}

// PUT /carrier/connector/market: a commander opened the carrier's commodity market. Replaces
// the market with what Market.json showed, unless a newer one is known.
func carrierMarket(c *gin.Context) {
	dto := carrierMarketDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	orders := make(entities.CarrierMarketOrders, 0, len(dto.Items))
	for _, item := range dto.Items {
		if err := commodity.Learn(c.Request.Context(), db.DB, item.ID, item.Commodity, item.Name, item.Category); err != nil {
			log.Println("learn commodity", item.Commodity, err)
		}
		orders = append(orders, entities.CarrierMarketOrder{
			Commodity: strings.ToLower(item.Commodity), Name: item.Name, Category: item.Category,
			Stock: item.Stock, BuyPrice: item.BuyPrice, Demand: item.Demand, SellPrice: item.SellPrice,
		})
	}

	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	var outcome string
	var cargoOutcome string
	ok = writeCarrierTx(c, cr.ID, func(tx *gorm.DB, cr *entities.Carrier) ([]string, error) {
		outcome = seeMarket(cr, at, orders)
		var err error
		cargoOutcome, err = floorCargo(tx, cr, at, orders)
		return columnsIf(outcome != outcomeOutdated, marketColumns), err
	})
	if ok {
		if cargoOutcome == outcomeChanged {
			logistics.NotifyCarrier(c.Request.Context(), db.DB, cr.ID)
		}
		c.JSON(200, gin.H{"success": true, "market": outcome, "cargo": cargoOutcome})
	}
}

type carrierTradeDto struct {
	MarketID  string     `json:"marketId" binding:"required"`
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	Commodity string     `json:"commodity" binding:"required,max=64"`
	// The commander's side: "buy" (MarketBuy, from the carrier) or "sell" (MarketSell, to it).
	Kind  string `json:"kind" binding:"required,oneof=buy sell"`
	Count int64  `json:"count" binding:"required,min=1"`
}

// PUT /carrier/connector/trade: a commander bought from or sold to the carrier's commodity
// market. Lowers what the carrier still sells or buys, for trades after the market was seen.
func carrierTrade(c *gin.Context) {
	dto := carrierTradeDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}

	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	var outcome string
	var cargoOutcome string
	ok = writeCarrierTx(c, cr.ID, func(tx *gorm.DB, cr *entities.Carrier) ([]string, error) {
		outcome = tradeAtMarket(cr, at, dto.Commodity, dto.Kind == "buy", dto.Count)
		delta := dto.Count
		if dto.Kind == "buy" {
			delta = -delta
		}
		var err error
		cargoOutcome, err = moveCargo(tx, cr, at, dto.Commodity, delta)
		columns := columnsIf(outcome == outcomeChanged, marketColumns)
		return append(columns, columnsIf(changeStored(cr, at, delta), []string{"CargoChange"})...), err
	})
	if ok {
		if cargoOutcome == outcomeChanged {
			logistics.NotifyCarrier(c.Request.Context(), db.DB, cr.ID)
		}
		c.JSON(200, gin.H{"success": true, "market": outcome, "cargo": cargoOutcome})
	}
}

func columnsIf(save bool, columns []string) []string {
	if !save {
		return nil
	}
	return columns
}

// writeCarrier applies change to the carrier under a row lock and saves only the columns
// change returns (none: nothing is saved). Connector writes that arrive together then
// neither lose updates (two trades) nor overwrite each other's fields (a sighting and a
// trade). On failure the error response is already written.
func writeCarrier(c *gin.Context, id uuid.UUID, change func(cr *entities.Carrier) []string) bool {
	return writeCarrierTx(c, id, func(_ *gorm.DB, cr *entities.Carrier) ([]string, error) {
		return change(cr), nil
	})
}

// writeCarrierTx is writeCarrier for changes that also write other tables (the cargo ledger)
// in the same transaction, under the carrier's lock. A change to the carrier itself (where it
// is, its orders, its space) reaches the logistics operations showing it.
func writeCarrierTx(c *gin.Context, id uuid.UUID, change func(tx *gorm.DB, cr *entities.Carrier) ([]string, error)) bool {
	saved := false
	err := db.DB.Transaction(func(tx *gorm.DB) error {
		cr := &entities.Carrier{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(cr).Error; err != nil {
			return err
		}
		columns, err := change(tx, cr)
		if err != nil || len(columns) == 0 {
			return err
		}
		saved = true
		return tx.Model(cr).Select(slices.Concat(columns, []string{"UpdatedAt"})).Updates(cr).Error
	})
	if err != nil {
		c.Error(err)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return false
	}
	if saved {
		logistics.NotifyCarrier(c.Request.Context(), db.DB, id)
	}
	return true
}

// connectorCarrier loads the carrier a connector write targets and checks that the caller may
// write it, from the journal of one of their commanders. On failure the error response is
// already written.
func connectorCarrier(c *gin.Context, marketID string) (*entities.Carrier, bool) {
	user := c.MustGet("user").(*entities.User)
	desktop := desktopSessionFrom(c)
	var token *entities.ApiToken
	if value, exists := c.Get("token"); exists {
		token, _ = value.(*entities.ApiToken)
	}

	if err := auth.RequireOwnCommander(c, user); err != nil {
		errors.ReturnWithError(c, err)
		return nil, false
	}

	limitKey := "user:" + user.ID.String()
	if desktop != nil {
		limitKey = "session:" + desktop.ID.String()
	}
	if !auth.AllowConnectorWrite(c.Request.Context(), limitKey) {
		errors.ReturnWithError(c, carrier.ErrRateLimited)
		return nil, false
	}

	cr := &entities.Carrier{}
	if res := db.DB.Where("market_id = ?", marketID).First(cr); res.Error != nil {
		// Any signed-in user may update any carrier, so its existence is no secret.
		errors.ReturnWithError(c, carrier.ErrCarrierNotFound)
		return nil, false
	}

	if !connectorWriteAllowed(user, token, cr) {
		errors.ReturnWithError(c, carrier.ErrForbidden)
		return nil, false
	}

	return cr, true
}

// connectorWriteAllowed: every signed-in user, through the desktop app or the website, may
// report what their journal shows about any carrier. The journal is the source of truth for
// these facts, and the connector can't touch the website's own fields (market ID, name,
// callsign, owner, category). An API token keeps the carriers it was given: its user's own,
// all of them for an admin, and those it has write access to.
func connectorWriteAllowed(user *entities.User, token *entities.ApiToken, cr *entities.Carrier) bool {
	if token == nil {
		return true
	}
	ownsCarrier := cr.OwnerID != nil && *cr.OwnerID == user.ID
	return ownsCarrier || user.IsAdmin || token.HasWriteAccessToCarrier(cr.ID)
}
