package carrier

import (
	"net/http"
	"time"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/serialize"
	"ruehrstaat-backend/services/carrier"
	"ruehrstaat-backend/services/commodity"
	"ruehrstaat-backend/services/logistics"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The cargo ledger: what is in a carrier's hold. The journal shows only what a carrier lists
// for sale, so the owner counts the hold once; after that every purchase, sale and transfer
// at the carrier that a commander's app reports moves the count. A commodity is tracked once
// it is counted (or once the whole hold is), and changes from before the count are in it.

const outcomeUntracked = "untracked"

var cargoStatsColumns = []string{"CargoSpace", "CargoUsed", "CargoChange", "CargoSince", "ServicesSpace", "ShipPacksSpace", "ModulePacksSpace", "CargoReserved"}

// cargoBase is when a commodity's count was last set: its own count or the whole hold's.
func cargoBase(cr *entities.Carrier, row *entities.CarrierCargo) *time.Time {
	base := cr.CargoCountedAt
	if row != nil && row.CountedAt != nil && (base == nil || row.CountedAt.After(*base)) {
		base = row.CountedAt
	}
	return base
}

func findCargo(tx *gorm.DB, carrierID uuid.UUID, symbol string) (*entities.CarrierCargo, error) {
	row := &entities.CarrierCargo{}
	err := tx.Where("carrier_id = ? AND commodity = ?", carrierID, symbol).First(row).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	return row, err
}

// moveCargo adds delta tonnes of a commodity to the hold (negative: taken out) at journal
// time at. The carrier must be locked.
func moveCargo(tx *gorm.DB, cr *entities.Carrier, at time.Time, name string, delta int64) (string, error) {
	symbol := commodity.Symbol(name)
	row, err := findCargo(tx, cr.ID, symbol)
	if err != nil {
		return "", err
	}
	base := cargoBase(cr, row)
	if base == nil {
		return outcomeUntracked, nil
	}
	if !at.After(*base) {
		return outcomeOutdated, nil
	}
	if row == nil {
		row = &entities.CarrierCargo{CarrierID: cr.ID, Commodity: symbol, Count: max(0, delta), ChangedAt: at}
		return outcomeChanged, tx.Create(row).Error
	}
	count := max(0, row.Count+delta)
	if count == row.Count {
		return outcomeUnchanged, nil
	}
	row.Count = count
	if at.After(row.ChangedAt) {
		row.ChangedAt = at
	}
	return outcomeChanged, tx.Model(row).Select("Count", "ChangedAt", "UpdatedAt").Updates(row).Error
}

// changeStored follows what the carrier stores through a trade or transfer of delta tonnes
// after the owner's last CarrierStats, so its free space stays current until the next one. It
// reports whether CargoChange moved; the carrier must be locked.
func changeStored(cr *entities.Carrier, at time.Time, delta int64) bool {
	if cr.CargoSince == nil || !at.After(*cr.CargoSince) || delta == 0 {
		return false
	}
	change := max(cr.CargoChange+int(delta), -cr.CargoUsed)
	if change == cr.CargoChange {
		return false
	}
	cr.CargoChange = change
	return true
}

// floorCargo raises counts to what the market lists for sale at journal time at: a carrier
// can't sell more than it holds. Markets seen before a commodity's latest change are skipped.
func floorCargo(tx *gorm.DB, cr *entities.Carrier, at time.Time, orders entities.CarrierMarketOrders) (string, error) {
	outcome := outcomeUnchanged
	for _, order := range orders {
		if order.Stock <= 0 {
			continue
		}
		symbol := commodity.Symbol(order.Commodity)
		row, err := findCargo(tx, cr.ID, symbol)
		if err != nil {
			return "", err
		}
		base := cargoBase(cr, row)
		if base == nil || !at.After(*base) || (row != nil && !at.After(row.ChangedAt)) {
			continue
		}
		if row == nil {
			row = &entities.CarrierCargo{CarrierID: cr.ID, Commodity: symbol, Count: order.Stock, ChangedAt: at}
			if err := tx.Create(row).Error; err != nil {
				return "", err
			}
			outcome = outcomeChanged
			continue
		}
		if row.Count >= order.Stock {
			continue
		}
		row.Count, row.ChangedAt = order.Stock, at
		if err := tx.Model(row).Select("Count", "ChangedAt", "UpdatedAt").Updates(row).Error; err != nil {
			return "", err
		}
		outcome = outcomeChanged
	}
	return outcome, nil
}

type cargoTransferItemDto struct {
	Commodity string `json:"commodity" binding:"required,max=64"`
	Count     int64  `json:"count" binding:"required,min=1"`
	Direction string `json:"direction" binding:"required,oneof=tocarrier toship"`
}

type cargoTransferDto struct {
	// The carrier the commander is docked at; CargoTransfer doesn't name it.
	MarketID  string                 `json:"marketId" binding:"required"`
	Timestamp *time.Time             `json:"timestamp" binding:"required"`
	Transfers []cargoTransferItemDto `json:"transfers" binding:"required,min=1,max=100,dive"`
}

// PUT /carrier/connector/transfer: a commander moved cargo between their ship and the carrier
// they are docked at.
func carrierCargoTransfer(c *gin.Context) {
	dto := cargoTransferDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	cr, ok := connectorCarrier(c, dto.MarketID)
	if !ok {
		return
	}
	at := journalTime(dto.Timestamp, time.Now(), maxClockSkew)
	outcome := outcomeUnchanged
	ok = writeCarrierTx(c, cr.ID, func(tx *gorm.DB, cr *entities.Carrier) ([]string, error) {
		stored := false
		for _, t := range dto.Transfers {
			delta := t.Count
			if t.Direction == "toship" {
				delta = -delta
			}
			result, err := moveCargo(tx, cr, at, t.Commodity, delta)
			if err != nil {
				return nil, err
			}
			if result == outcomeChanged || outcome == outcomeUnchanged {
				outcome = result
			}
			stored = changeStored(cr, at, delta) || stored
		}
		return columnsIf(stored, []string{"CargoChange"}), nil
	})
	if ok {
		if outcome == outcomeChanged {
			logistics.NotifyCarrier(c.Request.Context(), db.DB, cr.ID)
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "cargo": outcome})
	}
}

type cargoCountItemDto struct {
	Commodity string `json:"commodity" binding:"required,max=64"`
	Count     int64  `json:"count" binding:"min=0,max=100000"`
}

type cargoCountDto struct {
	Items []cargoCountItemDto `json:"items" binding:"max=500,dive"`
	// The items are the whole hold: everything not listed is 0 t.
	WholeHold bool `json:"wholeHold"`
	// Whether the tritium in the hold is reserve fuel; unchanged when left out.
	TritiumReserve *bool `json:"tritiumReserve"`
}

type cargoItemResponse struct {
	Commodity string     `json:"commodity"`
	Name      string     `json:"name"`
	Category  string     `json:"category"`
	Count     int64      `json:"count"`
	CountedAt *time.Time `json:"countedAt"`
	ChangedAt time.Time  `json:"changedAt"`
}

type cargoResponse struct {
	// When the owner last counted the whole hold; commodities not listed are 0 t since.
	CountedAt *time.Time          `json:"countedAt"`
	Items     []cargoItemResponse `json:"items"`
	// From the owner's CarrierStats, for owners and admins only: everything stored, whether
	// tracked or not.
	CargoUsed  *int       `json:"cargoUsed,omitempty"`
	CargoSpace *int       `json:"cargoSpace,omitempty"`
	CargoSince *time.Time `json:"cargoSince,omitempty"`
	CanCount   bool       `json:"canCount"`
	// The owner keeps the tritium in the hold as reserve fuel.
	TritiumReserve bool `json:"tritiumReserve"`
}

func cargoView(tx *gorm.DB, cr *entities.Carrier, user *entities.User) (*cargoResponse, error) {
	var rows []entities.CarrierCargo
	if err := tx.Where("carrier_id = ?", cr.ID).Order("commodity").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &cargoResponse{CountedAt: cr.CargoCountedAt, Items: make([]cargoItemResponse, 0, len(rows)), CanCount: logistics.CanManageCarrier(user, cr), TritiumReserve: cr.TritiumReserve}
	for _, row := range rows {
		item := cargoItemResponse{Commodity: row.Commodity, Name: row.Commodity, Count: row.Count, CountedAt: row.CountedAt, ChangedAt: row.ChangedAt}
		if known, ok := commodity.Lookup(row.Commodity); ok {
			item.Name, item.Category = known.Name, known.Category
		}
		out.Items = append(out.Items, item)
	}
	if out.CanCount && cr.CargoSince != nil {
		out.CargoUsed, out.CargoSpace, out.CargoSince = &cr.CargoUsed, &cr.CargoSpace, cr.CargoSince
	}
	return out, nil
}

func cargoCarrier(c *gin.Context) (*entities.Carrier, *entities.User, bool) {
	user := c.MustGet("user").(*entities.User)
	if !logistics.CanTakePart(user) {
		errors.ReturnWithError(c, carrier.ErrForbidden)
		return nil, nil, false
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		errors.ReturnWithError(c, carrier.ErrCarrierNotFound)
		return nil, nil, false
	}
	cr := &entities.Carrier{}
	if err := db.DB.Where("id = ?", id).First(cr).Error; err != nil {
		errors.ReturnWithError(c, carrier.ErrCarrierNotFound)
		return nil, nil, false
	}
	return cr, user, true
}

// GET /carrier/:id/cargo: the ledger, for squadron members.
func getCarrierCargo(c *gin.Context) {
	cr, user, ok := cargoCarrier(c)
	if !ok {
		return
	}
	// An API token reads only the carriers it was granted, as on GET /carrier/:id.
	if value, viaToken := c.Get("token"); viaToken && !user.IsAdmin {
		token := value.(*entities.ApiToken)
		if !token.HasFullReadAccess && (cr.OwnerID == nil || *cr.OwnerID != user.ID) && !token.HasReadAccessToCarrier(cr.ID) {
			errors.ReturnWithError(c, carrier.ErrForbidden)
			return
		}
	}
	view, err := cargoView(db.DB, cr, user)
	if err != nil {
		c.Error(err)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return
	}
	c.JSON(http.StatusOK, view)
}

// PUT /carrier/:id/cargo: the owner (or an admin) counts the hold, all of it or some
// commodities. Counts replace what the ledger had.
func countCarrierCargo(c *gin.Context) {
	cr, user, ok := cargoCarrier(c)
	if !ok {
		return
	}
	if !logistics.CanManageCarrier(user, cr) {
		errors.ReturnWithError(c, carrier.ErrForbidden)
		return
	}
	dto := cargoCountDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	counts := map[string]int64{}
	for _, item := range dto.Items {
		known, ok := commodity.Lookup(item.Commodity)
		if !ok {
			errors.ReturnWithError(c, dtoerr.InvalidDTO)
			return
		}
		counts[known.Symbol] = item.Count
	}

	now := time.Now().UTC()
	ok = writeCarrierTx(c, cr.ID, func(tx *gorm.DB, cr *entities.Carrier) ([]string, error) {
		if dto.WholeHold {
			if err := tx.Where("carrier_id = ?", cr.ID).Delete(&entities.CarrierCargo{}).Error; err != nil {
				return nil, err
			}
		}
		for symbol, count := range counts {
			row := entities.CarrierCargo{CarrierID: cr.ID, Commodity: symbol, Count: count, CountedAt: &now, ChangedAt: now}
			if err := tx.Save(&row).Error; err != nil {
				return nil, err
			}
		}
		columns := []string{}
		if dto.TritiumReserve != nil && *dto.TritiumReserve != cr.TritiumReserve {
			cr.TritiumReserve = *dto.TritiumReserve
			columns = append(columns, "TritiumReserve")
		}
		if dto.WholeHold {
			cr.CargoCountedAt = &now
			columns = append(columns, "CargoCountedAt")
		}
		return columns, nil
	})
	if !ok {
		return
	}
	logistics.NotifyCarrier(c.Request.Context(), db.DB, cr.ID)
	if err := db.DB.Where("id = ?", cr.ID).First(cr).Error; err != nil {
		c.Error(err)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return
	}
	view, err := cargoView(db.DB, cr, user)
	if err != nil {
		c.Error(err)
		errors.ReturnWithError(c, carrier.ErrInternalServerError)
		return
	}
	c.JSON(http.StatusOK, view)
}

// tritiumSymbol is tritium in the cargo ledger.
const tritiumSymbol = "tritium"

// loadFuelReserve sets FuelReserve on the carriers whose owner keeps the tritium in the hold
// as reserve fuel: what the ledger has, 0 t without a row.
func loadFuelReserve(tx *gorm.DB, carriers ...*entities.Carrier) error {
	ids := []uuid.UUID{}
	for _, cr := range carriers {
		if cr.TritiumReserve {
			ids = append(ids, cr.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []entities.CarrierCargo
	if err := tx.Where("carrier_id IN ? AND commodity = ?", ids, tritiumSymbol).Find(&rows).Error; err != nil {
		return err
	}
	held := map[uuid.UUID]int64{}
	for _, row := range rows {
		held[row.CarrierID] = row.Count
	}
	for _, cr := range carriers {
		if cr.TritiumReserve {
			reserve := held[cr.ID]
			cr.FuelReserve = &reserve
		}
	}
	return nil
}

// withFuelReserve loads the reserve for full carriers. Without it they still show the depot,
// so a failed lookup is only logged.
func withFuelReserve(c *gin.Context, s *serialize.CarrierSerializer, carriers ...*entities.Carrier) {
	if !s.Full {
		return
	}
	if err := loadFuelReserve(db.DB, carriers...); err != nil {
		c.Error(err)
	}
}
