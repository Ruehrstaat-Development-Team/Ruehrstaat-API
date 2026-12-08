package logistics

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/commodity"
	"ruehrstaat-backend/services/galaxy"
	"ruehrstaat-backend/services/logistics"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The connector routes take what a commander's journal shows. Every journal time is UTC in
// RFC 3339, as the journal writes it; an upload older than what is stored changes nothing.

type depotResourceDto struct {
	// Journal symbol, as the event names it without "$" and "_name;" ("steel").
	Commodity string `json:"commodity" binding:"required,max=64"`
	Required  int64  `json:"required" binding:"min=0"`
	Provided  int64  `json:"provided" binding:"min=0"`
	Payment   int64  `json:"payment" binding:"min=0"`
}

type depotDto struct {
	MarketID  string     `json:"marketId" binding:"required,max=20"`
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	// From the Docked event before it; empty when the app didn't see one.
	Name        string             `json:"name" binding:"max=128"`
	System      string             `json:"system" binding:"max=128"`
	StationType string             `json:"stationType" binding:"max=64"`
	Progress    float64            `json:"progress" binding:"min=0,max=1"`
	Complete    bool               `json:"complete"`
	Failed      bool               `json:"failed"`
	Resources   []depotResourceDto `json:"resources" binding:"max=100,dive"`
}

type cargoItemDto struct {
	Commodity string `json:"commodity" binding:"required,max=64"`
	Count     int64  `json:"count" binding:"min=0"`
}

type cargoDto struct {
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	// The ship's whole hold without mission cargo; an empty list is an empty hold.
	Items []cargoItemDto `json:"items" binding:"max=500,dive"`
}

type saleDto struct {
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	MarketID  string     `json:"marketId" binding:"required,max=20"`
	// From the Docked event before it; empty when the app didn't see one.
	Station   string `json:"station" binding:"max=128"`
	System    string `json:"system" binding:"max=128"`
	Commodity string `json:"commodity" binding:"required,max=64"`
	Count     int64  `json:"count" binding:"required,min=1,max=100000"`
	SellPrice int64  `json:"sellPrice" binding:"min=0"`
}

// connectorUser signs in the desktop app, checks that the journal is one of the user's
// commanders and counts the upload against its limit, shared with the carrier connector.
func connectorUser(c *gin.Context) (*entities.User, bool) {
	user, session, err := auth.RequireDesktopAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return nil, false
	}
	if err := auth.RequireOwnCommander(c, user); err != nil {
		errors.ReturnWithError(c, err)
		return nil, false
	}
	if !auth.AllowConnectorWrite(c.Request.Context(), "session:"+session.ID.String()) {
		errors.ReturnWithError(c, logistics.ErrRateLimited)
		return nil, false
	}
	return user, true
}

// PUT /logistics/connector/depot: a commander is docked at a construction site
// (ColonisationConstructionDepot). Any signed-in commander may report sites.
func connectorDepot(c *gin.Context) {
	if _, ok := connectorUser(c); !ok {
		return
	}
	dto := depotDto{}
	if !bindJSON(c, &dto) {
		return
	}
	marketID, ok := parseMarketID(dto.MarketID)
	if !ok {
		errors.ReturnWithError(c, logistics.ErrSiteNotFound)
		return
	}
	resources := make(entities.ConstructionResources, 0, len(dto.Resources))
	for _, r := range dto.Resources {
		resources = append(resources, entities.ConstructionResource{
			Commodity: commodity.Symbol(r.Commodity), Required: r.Required, Provided: min(r.Provided, r.Required), Payment: r.Payment,
		})
	}

	at := journalTime(dto.Timestamp, time.Now())
	outcome := outcomeChanged
	err := db.DB.Transaction(func(tx *gorm.DB) error {
		site := &entities.ConstructionSite{}
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("market_id = ?", marketID).First(site).Error
		isNew := err == gorm.ErrRecordNotFound
		if err != nil && !isNew {
			return err
		}
		if !isNew && at.Before(site.SeenAt) {
			outcome = outcomeOutdated
			return nil
		}
		if !isNew && site.Progress == dto.Progress && site.Complete == dto.Complete && site.Failed == dto.Failed && slices.Equal(site.Resources, resources) {
			outcome = outcomeUnchanged
		}
		site.MarketID = marketID
		site.SeenAt = at
		site.Progress, site.Complete, site.Failed, site.Resources = dto.Progress, dto.Complete, dto.Failed, resources
		// The name comes from the Docked event, which the app may not have seen.
		if name := strings.TrimSpace(dto.Name); name != "" {
			site.Name = name
		}
		if system := strings.TrimSpace(dto.System); system != "" {
			site.System = system
		}
		if stationType := strings.TrimSpace(dto.StationType); stationType != "" {
			site.StationType = stationType
		}
		if isNew {
			return tx.Create(site).Error
		}
		if err := tx.Save(site).Error; err != nil {
			return err
		}
		if site.Complete {
			return finishOperations(tx, marketID)
		}
		return nil
	})
	if err != nil {
		internal(c, err)
		return
	}
	if outcome == outcomeChanged {
		logistics.NotifySite(c.Request.Context(), db.DB, marketID)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "site": outcome})
}

// PUT /logistics/connector/cargo: the commander's ship cargo (Cargo.json). It counts in
// the operations they take part in. Each of the account's commanders has its own ship, so
// switching to another one doesn't replace the cargo the first still carries.
func connectorCargo(c *gin.Context) {
	user, ok := connectorUser(c)
	if !ok {
		return
	}
	dto := cargoDto{}
	if !bindJSON(c, &dto) {
		return
	}
	totals := map[string]int64{}
	var order []string
	for _, item := range dto.Items {
		symbol := commodity.Symbol(item.Commodity)
		if _, seen := totals[symbol]; !seen {
			order = append(order, symbol)
		}
		totals[symbol] += item.Count
	}
	items := make(entities.CargoItems, 0, len(order))
	for _, symbol := range order {
		if totals[symbol] > 0 {
			items = append(items, entities.CargoItem{Commodity: symbol, Count: totals[symbol]})
		}
	}

	commander := commanderKey(auth.JournalCommander(c))
	at := journalTime(dto.Timestamp, time.Now())
	outcome := outcomeChanged
	err := db.DB.Transaction(func(tx *gorm.DB) error {
		cargo := &entities.CommanderCargo{}
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND commander = ?", user.ID, commander).First(cargo).Error
		isNew := err == gorm.ErrRecordNotFound
		if err != nil && !isNew {
			return err
		}
		if !isNew && at.Before(cargo.SeenAt) {
			outcome = outcomeOutdated
			return nil
		}
		if !isNew && slices.Equal(cargo.Items, items) {
			outcome = outcomeUnchanged
		}
		if isNew {
			return tx.Create(&entities.CommanderCargo{UserID: user.ID, Commander: commander, Items: items, SeenAt: at}).Error
		}
		// Not Save: it takes a row whose commander is "" (an upload without one) for a new one.
		return tx.Model(&entities.CommanderCargo{}).Where("user_id = ? AND commander = ?", user.ID, commander).
			Updates(map[string]any{"items": items, "seen_at": at, "updated_at": time.Now()}).Error
	})
	if err != nil {
		internal(c, err)
		return
	}
	if outcome == outcomeChanged {
		logistics.NotifyUser(c.Request.Context(), db.DB, user.ID)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "cargo": outcome})
}

// commanderKey is how a commander's ship cargo is stored: names are unique in the game
// regardless of case.
func commanderKey(name string) string {
	key := []rune(strings.ToLower(name))
	if len(key) > 255 {
		key = key[:255]
	}
	return string(key)
}

// finishOperations moves the running operations building a finished site to done.
func finishOperations(tx *gorm.DB, marketID int64) error {
	var operations []entities.LogisticsOperation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("site_market_id = ? AND status = ? AND phase <> ?", marketID, entities.OperationActive, entities.PhaseDone).
		Find(&operations).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	for i := range operations {
		op := &operations[i]
		op.Phase = entities.PhaseDone
		op.History = append(op.History, entities.PhaseChange{Phase: entities.PhaseDone, At: now})
		if err := tx.Model(op).Select("Phase", "History", "UpdatedAt").Updates(op).Error; err != nil {
			return err
		}
	}
	return nil
}

// PUT /logistics/connector/sale: the commander sold at a station's commodity market
// (MarketSell). The app sends every such sale; it is kept only where it is a sale at the
// destination of a running operation the commander takes part in, once for each, and dropped
// unstored everywhere else. A destination is matched by its market once a sale there showed
// it, before that by station and system name, which then pins the market.
func connectorSale(c *gin.Context) {
	user, ok := connectorUser(c)
	if !ok {
		return
	}
	dto := saleDto{}
	if !bindJSON(c, &dto) {
		return
	}
	marketID, ok := parseMarketID(dto.MarketID)
	if !ok {
		errors.ReturnWithError(c, logistics.ErrInvalidID)
		return
	}
	symbol := commodity.Symbol(dto.Commodity)
	at := journalTime(dto.Timestamp, time.Now())

	var counted []uuid.UUID
	err := db.DB.Transaction(func(tx *gorm.DB) error {
		// A carrier's market is nobody's destination: trades there move the carrier's cargo.
		var carriers int64
		if err := tx.Model(&entities.Carrier{}).Where("market_id = ?", formatMarketID(marketID)).Count(&carriers).Error; err != nil {
			return err
		}
		if carriers > 0 {
			return nil
		}
		var candidates []entities.LogisticsOperation
		err := tx.Model(&entities.LogisticsOperation{}).
			Joins("JOIN logistics_participants p ON p.operation_id = logistics_operations.id AND p.user_id = ? AND p.joined_at <= ?", user.ID, at).
			Joins("JOIN logistics_operation_targets t ON t.operation_id = logistics_operations.id AND t.commodity = ?", symbol).
			Where("logistics_operations.status = ? AND logistics_operations.type IN ? AND logistics_operations.phase IN ?", entities.OperationActive, entities.SellingTypes, entities.SellingPhases).
			Where("(logistics_operations.destination_market_id = ? OR logistics_operations.destination_market_id IS NULL)", marketID).
			Find(&candidates).Error
		if err != nil {
			return err
		}
		for _, op := range candidates {
			if op.DestinationMarketID == nil {
				if !namedDestination(op, dto.Station, dto.System) {
					continue
				}
				pinned := tx.Model(&entities.LogisticsOperation{}).Where("id = ? AND destination_market_id IS NULL", op.ID).Update("destination_market_id", marketID)
				if pinned.Error != nil {
					return pinned.Error
				}
			}
			sale := entities.LogisticsSale{
				ID: uuid.New(), OperationID: op.ID, UserID: user.ID, MarketID: marketID, Commodity: symbol, SoldAt: at, Count: dto.Count, Price: dto.SellPrice,
			}
			created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&sale)
			if created.Error != nil {
				return created.Error
			}
			if created.RowsAffected > 0 {
				counted = append(counted, op.ID)
			}
		}
		return nil
	})
	if err != nil {
		internal(c, err)
		return
	}
	if len(counted) > 0 {
		logistics.Notify(c.Request.Context(), counted...)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "counted": len(counted)})
}

// namedDestination reports whether a station is an operation's destination by its name, for
// an operation whose destination market isn't known yet.
func namedDestination(op entities.LogisticsOperation, station, system string) bool {
	return galaxy.SameName(op.Station, station) && (op.System == "" || galaxy.SameName(op.System, system))
}
